"""Writes reference.json, what Smart Turn's own feature extractor makes of the
test's signal:

    uv run --no-project --with 'transformers<5' --with numpy reference.py > reference.json
"""

import json

import numpy as np
from transformers import WhisperFeatureExtractor

RATE, SAMPLES = 16000, 8 * 16000
# Of 64000 values, enough to see any difference in every band.
EVERY = 97

signal = np.zeros(SAMPLES)
seed = 1
for i in range(3 * RATE, SAMPLES):
    seed = (seed * 1664525 + 1013904223) & 0xFFFFFFFF
    t = i / RATE
    signal[i] = 0.4 * np.sin(2 * np.pi * (150 * t + 90 * t * t)) * abs(np.sin(5 * t))
    signal[i] += 0.02 * ((seed >> 16) / 32768 - 1)
made = WhisperFeatureExtractor(chunk_length=8)(
    signal.astype(np.float32),
    sampling_rate=RATE,
    return_tensors="np",
    padding="max_length",
    max_length=SAMPLES,
    truncation=True,
    do_normalize=True,
).input_features
print(json.dumps([round(float(v), 6) for v in made.ravel()[::EVERY]]))
