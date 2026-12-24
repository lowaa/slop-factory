# /// script
# requires-python = ">=3.11"
# dependencies = ["numpy", "soundfile", "soxr"]
# ///
"""Fetches the open recordings that the accuracy test scores.

    uv run fetch.py DIRECTORY         # what clips.json lists, checked against it
    uv run fetch.py --pin DIRECTORY   # chooses them again, and writes clips.json

Common Voice 17 (Mozilla, CC0): everyone in the English test set whose accent
is given as Australian. Smart Turn's test data (Daily, CC BY 4.0): English
turns, labelled as finished or not. Nothing of either is kept in this repo.
"""

import hashlib
import io
import json
import sys
import urllib.parse
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

import soundfile
import soxr

API = "https://datasets-server.huggingface.co/filter?"
PINS = Path(__file__).with_name("clips.json")
RATE = 16000
PEOPLE = "\"language\"='eng' AND \"synthetic\"=false AND \"endpoint_bool\"="
MADE = "\"language\"='eng' AND \"synthetic\"=true AND "
# name, dataset, config, split, filter, how many
SETS: list[tuple[str, str, str, str, str, int]] = [
    ("australian", "fixie-ai/common_voice_17_0", "en", "test", "\"accent\"='Australian English'", 100),
    ("finished", "pipecat-ai/smart-turn-data-v3.2-test", "default", "train", PEOPLE + "true", 100),
    ("unfinished", "pipecat-ai/smart-turn-data-v3.2-test", "default", "train", PEOPLE + "false", 100),
    ("filler_inside", "pipecat-ai/smart-turn-data-v3.2-test", "default", "train", MADE + '"endpoint_bool"=true AND "midfiller"=true', 50),
    ("filler_last", "pipecat-ai/smart-turn-data-v3.2-test", "default", "train", MADE + '"endpoint_bool"=false AND "endfiller"=true', 50),
]


def get(url: str) -> bytes:
    request = urllib.request.Request(url, headers={"User-Agent": "dataset-fetch"})
    with urllib.request.urlopen(request, timeout=60) as answer:
        return answer.read()


def fetch(to: Path, name: str, row: dict) -> dict:
    raw = get(row["row"]["audio"][0]["src"])
    samples, rate = soundfile.read(io.BytesIO(raw), dtype="float32", always_2d=True)
    file = f"{name}-{row['row_idx']}.wav"
    soundfile.write(to / file, soxr.resample(samples.mean(axis=1), rate, RATE), RATE, subtype="PCM_16")
    clip = {"set": name, "file": file, "sha256": hashlib.sha256(raw).hexdigest()}
    if text := row["row"].get("sentence"):
        clip["text"] = text
    return clip


def main() -> None:
    args = sys.argv[1:]
    pin = "--pin" in args
    to = Path([a for a in args if a != "--pin"][0])
    to.mkdir(parents=True, exist_ok=True)
    clips: list[dict] = []
    with ThreadPoolExecutor(8) as pool:
        for name, dataset, config, split, where, most in SETS:
            query = {"dataset": dataset, "config": config, "split": split, "where": where, "length": most}
            rows = json.loads(get(API + urllib.parse.urlencode(query)))["rows"]
            clips += pool.map(lambda row, name=name: fetch(to, name, row), rows)
    if pin:
        PINS.write_text("[\n" + ",\n".join(json.dumps(c, ensure_ascii=False) for c in clips) + "\n]\n")
    elif clips != json.loads(PINS.read_text()):
        sys.exit("fetch.py: the recordings aren't the ones in clips.json, so the scores wouldn't compare")
    print(f"{len(clips)} recordings in {to}")


if __name__ == "__main__":
    main()
