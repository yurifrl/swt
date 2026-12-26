"""Fetch only the selected public CPU weights. No credentials or audio are involved."""
import hashlib
import os
from pathlib import Path
import shutil
import urllib.request

# Pinned ONNX exports from the onnx-asr maintainer. Keep each revision and
# its checksums together so a changed or partial download never gets loaded.
MODELS = {
    "cohere": (
        "cohere-transcribe-2.0-nano-onnx",
        "f9ea5867af8688f80787dc1eac46125de7d4d30b",
        {
            "config.json": "eb91ef4310ed2d7d7e3ec712c4c36c8cd5ac4abe832db1d67e0c8b2f3529402e",
            "alignment.json": "af2ca2afb9121c20ec68ab6c82aab44f810937f1923c6a45be3977443e9c12b2",
            "vocab.txt": "21ab6cd6f8e45f78021764f2e904e66434ff3a82508463a7f0a218eada320899",
            "encoder-model.int8.onnx": "7523ada1a369782df4e3339ec556c2d444f7a24475d8e9bd1ea15e74b6b43276",
            "decoder-model.int8.onnx": "634268cdee509a86d81546e1074cc657f864fc3b01c6c58544118347bc300be3",
        },
    ),
    "parakeet": (
        "parakeet-tdt-0.6b-v3-onnx",
        "14bad591109f9512ad41f964d38c55b3c5d4a67e",
        {
            "config.json": "eaab520009b972fb278a2ecdadb80661031aac7d14cda8b23b6a89eefe1ddd1c",
            "vocab.txt": "d58544679ea4bc6ac563d1f545eb7d474bd6cfa467f0a6e2c1dc1c7d37e3c35d",
            "encoder-model.int8.onnx": "9aae7296cc0207f48dab8f983a8a359ec21cf7bdc224d0e70af1a817681cc441",
            "decoder_joint-model.int8.onnx": "4a4a463225c6fb65618ce2d26b4a38e825a372a170b7dcbc1cd23a3e6d6dc5b0",
        },
    ),
    "silero": (
        "silero-vad-onnx",
        "4eb445749f1adca3812a6a971e870c7d344d733d",
        {"silero_vad.onnx": "f6f4407b41e05e277e7f5cfd9b9ae957b1dfe763c6076a934734c0b448e09b31"},
    ),
}


def digest(path):
    with path.open("rb") as file:
        return hashlib.file_digest(file, "sha256").hexdigest()


def ensure_model(name, cache):
    repo, revision, files = MODELS[name]
    root = Path(cache) / repo
    root.mkdir(parents=True, exist_ok=True)
    for filename, expected in files.items():
        path = root / filename
        if path.exists() and digest(path) == expected:
            continue
        url = f"https://huggingface.co/istupakov/{repo}/resolve/{revision}/{filename}"
        print(f"Downloading {repo}/{filename}", flush=True)
        temp = path.with_suffix(".partial")
        with urllib.request.urlopen(url, timeout=120) as response, temp.open("wb") as out:
            shutil.copyfileobj(response, out, length=1024 * 1024)
        if digest(temp) != expected:
            raise ValueError(f"Checksum mismatch for {filename}")
        os.replace(temp, path)
    return root
