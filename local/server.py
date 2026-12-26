"""Pod-local speech recognition. Only the requested model is resident."""
import io
import json
import os
import threading
import wave
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import onnx_asr
import onnxruntime as ort
import numpy as np

from models import ensure_model

SHORT_SECONDS = 28


class Recognizer:
    def __init__(self, name, cache, threads):
        if name not in ("cohere", "parakeet"):
            raise ValueError("Expected cohere or parakeet")
        ort.disable_telemetry_events()
        options = ort.SessionOptions()
        options.intra_op_num_threads = threads
        options.inter_op_num_threads = 1
        options.add_session_config_entry("session.intra_op.allow_spinning", "0")
        runtime = dict(providers=["CPUExecutionProvider"], sess_options=options)
        self.name = name
        # Parakeet's two-item batches left too little memory for a concurrent
        # memo in the 3 GiB container budget, even after a request finished.
        self.batch_size = 1 if name == "parakeet" else 2
        self.model = onnx_asr.load_model(
            path=ensure_model(name, cache), quantization="int8", **runtime
        )
        vad = onnx_asr.load_vad("silero", path=ensure_model("silero", cache), **runtime)
        self.long_form = self.model.with_vad(
            vad, max_speech_duration_s=SHORT_SECONDS, min_silence_duration_ms=500, speech_pad_ms=100
        )
        # Share the resident weights. Two long batches can exhaust the pod's
        # memory, but a voice memo can run alongside a meeting.
        self.short_lock = threading.Lock()
        self.long_lock = threading.Lock()

    def transcribe(self, audio):
        with wave.open(io.BytesIO(audio)) as source:
            rate = source.getframerate()
            if rate != 16000 or source.getnchannels() != 1 or source.getsampwidth() != 2:
                raise ValueError("Expected mono 16 kHz PCM")
            frames = source.getnframes()
            if not 0 < frames <= rate * 180:
                raise ValueError("Invalid segment length")
            pcm = source.readframes(frames)
            if len(pcm) != frames * 2:
                raise ValueError("Incomplete audio")
            samples = np.frombuffer(pcm, dtype="<i2").astype(np.float32) / 32768
        # Quiet microphones can fall below the speech detector's threshold.
        # Apply limited gain only below -34 dBFS RMS, before segmentation.
        rms = float(np.sqrt(np.mean(samples * samples)))
        if rms == 0:
            return ""
        if rms < 0.02:
            samples *= min(16.0, 0.02 / rms)
            np.clip(samples, -1.0, 1.0, out=samples)
        if len(samples) <= SHORT_SECONDS * rate:
            with self.short_lock:
                return self.model.recognize(samples, sample_rate=rate).strip()
        with self.long_lock:
            segments = self.long_form.recognize(samples, sample_rate=rate, batch_size=self.batch_size)
            return " ".join(part.text.strip() for part in segments if part.text.strip())


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        # Do not log request targets, payloads or transcripts.
        pass

    def respond(self, status, data):
        body = json.dumps(data).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path != "/readyz":
            return self.respond(404, {})
        self.respond(200, {"model": self.server.recognizer.name})

    def do_POST(self):
        if self.path != "/transcribe":
            return self.respond(404, {})
        if self.headers.get_content_type() != "audio/wav" or self.headers.get("Origin"):
            return self.respond(415, {})
        try:
            size = int(self.headers.get("Content-Length", "0"))
        except ValueError:
            return self.respond(400, {})
        if not 0 < size <= 44 + 180 * 16000 * 2:
            return self.respond(413, {})
        self.connection.settimeout(20)
        try:
            audio = self.rfile.read(size)
            if len(audio) != size:
                return self.respond(400, {})
            text = self.server.recognizer.transcribe(audio)
        except Exception as exc:
            print(f"Transcription failed ({type(exc).__name__})", flush=True)
            return self.respond(422, {})
        self.respond(200, {"text": text, "model": self.server.recognizer.name})


if __name__ == "__main__":
    recognizer = Recognizer(
        os.getenv("SWT_MODEL", "cohere"),
        os.getenv("SWT_MODEL_DIR", "/models"),
        int(os.getenv("SWT_THREADS", "3")),
    )
    with ThreadingHTTPServer(("127.0.0.1", 18787), Handler) as server:
        server.recognizer = recognizer
        print(f"{recognizer.name} ready on loopback", flush=True)
        server.serve_forever()
