# /// script
# requires-python = ">=3.11"
# dependencies = ["jiwer", "whisper-normalizer"]
# ///
"""Scores what TestAccuracyOfWords heard: uv run score.py DIRECTORY

The share of words that are wrong, after OpenAI's normaliser for Whisper, which
makes one of "colour" and "color" or "twenty" and "20". Exits 1 above a target.
"""

import json
import sys
from pathlib import Path

import jiwer
from whisper_normalizer.english import EnglishTextNormalizer

TARGETS = {"quiet": 0.05, "noise": 0.15}

plain = EnglishTextNormalizer()
heard = json.loads((Path(sys.argv[1]) / "heard.json").read_text())
missed = False
for name in sorted({h["Set"] for h in heard}):
    of = [h for h in heard if h["Set"] == name]
    wrong = jiwer.wer([plain(h["Said"]) for h in of], [plain(h["Heard"]) for h in of])
    target = TARGETS.get(name)
    missed |= target is not None and wrong >= target
    print(f"{name}: {wrong:.1%} of words wrong in {len(of)} clips" + (f", target {target:.0%}" if target else ""))
sys.exit(missed)
