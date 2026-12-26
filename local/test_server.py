"""Tests run with the recognition dependencies installed, without model downloads."""
import hashlib
import io
from pathlib import Path
import tempfile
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
        self.recognizer = Recognizer.__new__(Recognizer)
        self.recognizer.model = Mock()
        self.recognizer.model.recognize.return_value = " Olá "
        self.recognizer.long_form = Mock()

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
