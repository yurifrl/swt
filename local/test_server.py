"""Tests run with the recognition dependencies installed, without model downloads."""
import hashlib
import io
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
import tempfile
import threading
import unittest
from unittest.mock import Mock, patch
import wave

import numpy as np

from models import MODELS, ensure_model
from server import Recognizer


def wav(samples, rate=16000):
    audio = io.BytesIO()
    with wave.open(audio, "wb") as out:
        out.setnchannels(1)
        out.setsampwidth(2)
        out.setframerate(rate)
        out.writeframes(samples.astype("<i2").tobytes())
    return audio.getvalue()


class WaveformTests(unittest.TestCase):
    def setUp(self):
        self.recognizer = self.recognizer_for("cohere")
        self.recognizer.model.recognize.return_value = " Olá "

    @staticmethod
    def recognizer_for(name):
        with patch("server.ensure_model"), patch("server.onnx_asr.load_model"), patch(
            "server.onnx_asr.load_vad"
        ):
            return Recognizer(name, "/unused", 3)

    def test_quiet_speech_gain_is_bounded(self):
        data = np.full(16000, 10)
        self.assertEqual(self.recognizer.transcribe(wav(data)), "Olá")
        sent = self.recognizer.model.recognize.call_args.args[0]
        np.testing.assert_allclose(sent, data * 16 / 32768)
        data = np.full(16000, 2500)
        self.recognizer.transcribe(wav(data))
        sent = self.recognizer.model.recognize.call_args.args[0]
        np.testing.assert_allclose(sent, data / 32768)

    def test_silence(self):
        self.assertEqual(self.recognizer.transcribe(wav(np.zeros(16000))), "")
        self.recognizer.model.recognize.assert_not_called()

    def test_long_recordings_use_vad(self):
        self.recognizer.long_form.recognize.return_value = [
            Mock(text=" First. "), Mock(text=" "), Mock(text=" Next. "),
        ]
        self.assertEqual(self.recognizer.transcribe(wav(np.ones(16000 * 30))), "First. Next.")
        self.recognizer.model.recognize.assert_not_called()
        self.assertEqual(self.recognizer.long_form.recognize.call_args.kwargs["batch_size"], 2)

    def test_parakeet_limits_memory_during_long_recordings(self):
        recognizer = self.recognizer_for("parakeet")
        recognizer.transcribe(wav(np.ones(16000 * 30)))
        self.assertEqual(recognizer.long_form.recognize.call_args.kwargs["batch_size"], 1)

    def test_short_note_can_finish_before_a_meeting(self):
        entered = threading.Event()
        release = threading.Event()

        def meeting(*args, **kwargs):
            entered.set()
            if not release.wait(5):
                raise TimeoutError("short note stalled")
            return [Mock(text="Meeting")]

        self.recognizer.long_form.recognize.side_effect = meeting
        long_clip = wav(np.ones(16000 * 30))
        short_clip = wav(np.ones(16000 * 7))
        with ThreadPoolExecutor(max_workers=3) as workers:
            first = workers.submit(self.recognizer.transcribe, long_clip)
            try:
                self.assertTrue(entered.wait(2))
                second = workers.submit(self.recognizer.transcribe, long_clip)
                memo = workers.submit(self.recognizer.transcribe, short_clip)
                self.assertEqual(memo.result(timeout=2), "Olá")
                self.recognizer.long_form.recognize.assert_called_once()
            finally:
                release.set()
            self.assertEqual(first.result(timeout=2), "Meeting")
            self.assertEqual(second.result(timeout=2), "Meeting")

    def test_reject_invalid_audio(self):
        for data in [wav(np.ones(100), 48000), wav(np.ones(0)), wav(np.ones(16000))[:-10]]:
            with self.assertRaises(ValueError):
                self.recognizer.transcribe(data)


class WeightTests(unittest.TestCase):
    def test_bad_download_never_replaces_a_model(self):
        sha = hashlib.sha256(b"good").hexdigest()
        with tempfile.TemporaryDirectory() as cache, patch.dict(
            MODELS, {"fixture": ("fixture", "pinned", {"model.onnx": sha})}
        ), patch("models.urllib.request.urlopen") as get:
            path = Path(cache, "fixture", "model.onnx")
            path.parent.mkdir()
            path.write_bytes(b"stale")
            get.return_value = io.BytesIO(b"broken")
            with self.assertRaises(ValueError):
                ensure_model("fixture", cache)
            self.assertEqual(path.read_bytes(), b"stale")
            get.return_value = io.BytesIO(b"good")
            ensure_model("fixture", cache)
            self.assertEqual(path.read_bytes(), b"good")
            ensure_model("fixture", cache)
            self.assertEqual(get.call_count, 2)
