# /// script
# requires-python = ">=3.12"
# dependencies = ["numpy", "soundfile", "soxr"]
# ///
"""Fetches the open recordings that the accuracy test scores.

    uv run fetch.py DIRECTORY         # what clips.json lists, checked against it
    uv run fetch.py --pin DIRECTORY   # chooses them again, and writes clips.json
    uv run fetch.py --others DIRECTORY  # 2.4 GB: other people's words, to choose limits on

Common Voice 17 (Mozilla, CC0): everyone in the English test set whose accent
is given as Australian, and 300 clips from all over the training set. Smart
Turn's test data (Daily, CC BY 4.0): English turns, labelled as finished or not.
Speech Commands 0.02 (Google, CC BY 4.0): its test set, of people saying one word.
Multilingual Spoken Words (MLCommons, CC BY 4.0): "send" and what sounds like it, cut
out of Common Voice's sentences. Nothing of any is kept in this repo.

The clips that clips.json has an id for were sorted by their transcripts into
one sentence, several, and several that ask something. --pin leaves those alone.
"""

import gzip
import hashlib
import io
import itertools
import json
import shutil
import sys
import tarfile
import time
import urllib.error
import urllib.parse
import urllib.request
from collections.abc import Iterable
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

import soundfile
import soxr

API = "https://datasets-server.huggingface.co/filter?"
TURNS = "pipecat-ai/smart-turn-data-v3.2-test"
PINS = Path(__file__).with_name("clips.json")
RATE = 16000
WORDS = "https://storage.googleapis.com/download.tensorflow.org/data/speech_commands_test_set_v0.02.tar.gz"
WORDS_SHA256 = "cc2a00c1147c2254e9be3fa0f779d8c17421dc349b86366567a8edfa9acd51df"
# All of it, by some 2,600 people. testing_list.txt has the recordings of the test set.
ALL_WORDS = "https://storage.googleapis.com/download.tensorflow.org/data/speech_commands_v0.02.tar.gz"
ALL_WORDS_SHA256 = "af14739ee7dc311471de98f5f9d2c9191b18aedfe957f4a6ff791c709868ff58"
OTHERS = ("stop", "yes", "up", "off", "go", "down", "left")
OTHER_PEOPLE_EACH = 300
# Of each word there are about 400, by some 150 people: one of each person's.
PEOPLE_EACH = 150
# Its archives have the words in order, so few hold all that sound like "send".
SPOKEN = "https://huggingface.co/datasets/MLCommons/ml_spoken_words/resolve/0bc9df68e92fd6bb54176bf7eb29e2b9e97cb218/data/opus/en/{}/audio/{}.tar.gz"
# What limits are chosen by, and what then judges them: directory, split, archive, words.
ALONE = [
    ("alone/choosing", "train", 61, "second see self sell send sense sent"),
    ("alone/choosing", "train", 60, "said same sand say"),
    ("alone/judging", "test", 8, "sell send sense sent set spend stand ten"),
    ("alone/judging", "dev", 8, "send sense sent set spend stand ten"),
    ("agreeing/choosing", "train", 86, "yellow yes yesterday yet"),
    ("agreeing/judging", "test", 11, "yeah yellow yes yesterday yet"),
    ("agreeing/judging", "dev", 11, "yeah yellow yes yesterday yet"),
]
ANSWERS = ("send", "yes")
ANSWERS_EACH, SOUNDALIKES_EACH = 150, 40
PEOPLE = "\"language\"='eng' AND \"synthetic\"=false AND \"endpoint_bool\"="
MADE = "\"language\"='eng' AND \"synthetic\"=true AND "
# The training set has a speaker's clips side by side: a few from each of many places.
SPREAD = range(0, 4200, 140)
# name, dataset, config, split, filter, how many, from where
SETS: list[tuple[str, str, str, str, str, int, Iterable[int]]] = [
    ("australian", "fixie-ai/common_voice_17_0", "en", "test", "\"accent\"='Australian English'", 100, [0]),
    ("australian", "fixie-ai/common_voice_17_0", "en", "train", "\"accent\"='Australian English'", 10, SPREAD),
    ("finished", TURNS, "default", "train", PEOPLE + "true", 100, [0]),
    ("unfinished", TURNS, "default", "train", PEOPLE + "false", 100, [0]),
    ("filler_inside", TURNS, "default", "train", MADE + '"endpoint_bool"=true AND "midfiller"=true', 50, [0]),
    ("filler_last", TURNS, "default", "train", MADE + '"endpoint_bool"=false AND "endfiller"=true', 50, [0]),
]


def get(url: str, tries: int = 12) -> bytes:
    request = urllib.request.Request(url, headers={"User-Agent": "dataset-fetch"})
    try:
        with urllib.request.urlopen(request, timeout=60) as answer:
            return answer.read()
    except OSError as err:  # refused, cut off or too slow: urllib's are all of this kind
        # The server is often away for a moment, or asks for fewer calls.
        if tries == 1 or (isinstance(err, urllib.error.HTTPError) and err.code < 500 and err.code != 429):
            raise
    time.sleep(10)
    return get(url, tries - 1)


def rows(dataset: str, config: str, split: str, where: str, most: int, offset: int = 0) -> list[dict]:
    query = {"dataset": dataset, "config": config, "split": split, "where": where, "length": most, "offset": offset}
    return json.loads(get(API + urllib.parse.urlencode(query)))["rows"]


def fetch(to: Path, name: str, split: str, row: dict) -> dict:
    raw = get(row["row"]["audio"][0]["src"])
    samples, rate = soundfile.read(io.BytesIO(raw), dtype="float32", always_2d=True)
    file = f"{name}-{split}{row['row_idx']}.wav" if split == "train" and name == "australian" else f"{name}-{row['row_idx']}.wav"
    soundfile.write(to / file, soxr.resample(samples.mean(axis=1), rate, RATE), RATE, subtype="PCM_16")
    clip = {"set": name, "file": file, "sha256": hashlib.sha256(raw).hexdigest()}
    if text := row["row"].get("sentence"):
        clip["text"] = text
    if speaker := row["row"].get("client_id"):
        clip["speaker"] = hashlib.sha256(speaker.encode()).hexdigest()[:8]
    return clip


def fetch_words(to: Path) -> None:
    """Writes to/words/WORD/N.wav. The archive's own hash pins them."""
    raw = get(WORDS)
    if hashlib.sha256(raw).hexdigest() != WORDS_SHA256:
        sys.exit("fetch.py: Speech Commands isn't the version it was")
    said: dict[str, set[str]] = {}
    # Unpacked first: going back in a compressed file starts it over.
    with tarfile.open(fileobj=io.BytesIO(gzip.decompress(raw))) as archive:
        for member in sorted(archive.getmembers(), key=lambda m: m.name):
            word = Path(member.name).parent.name
            people = said.setdefault(word, set())
            person = Path(member.name).name.partition("_")[0]
            n = len(people)
            if not member.name.endswith(".wav") or not word.isalpha() or n == PEOPLE_EACH or person in people:
                continue
            people.add(person)
            samples, rate = soundfile.read(io.BytesIO(archive.extractfile(member).read()), dtype="int16")
            (to / "words" / word).mkdir(parents=True, exist_ok=True)
            soundfile.write(to / "words" / word / f"{n}.wav", samples, rate, subtype="PCM_16")


def fetch_others(to: Path) -> None:
    """Writes to/others/WORD/N.wav, of people who say nothing in the test set."""
    kept = to / "speech_commands_v0.02.tar.gz"
    if not kept.exists():
        part = kept.with_suffix(".part")
        with urllib.request.urlopen(ALL_WORDS, timeout=60) as answer, part.open("wb") as file:
            shutil.copyfileobj(answer, file, 1 << 20)
        part.rename(kept)
    with kept.open("rb") as file:
        if hashlib.file_digest(file, "sha256").hexdigest() != ALL_WORDS_SHA256:
            sys.exit(f"fetch.py: {kept} isn't the version it was")
    said: dict[str, dict[str, bytes]] = {word: {} for word in OTHERS}
    tested: set[str] = set()
    with tarfile.open(kept, mode="r|gz") as archive:
        for member in archive:
            path = Path(member.name)
            if path.name == "testing_list.txt":
                tested = {Path(line).name.partition("_")[0] for line in archive.extractfile(member).read().decode().split()}
            elif path.parent.name in said and path.name.endswith("_nohash_0.wav"):
                said[path.parent.name][path.name.partition("_")[0]] = archive.extractfile(member).read()
    if not tested:
        sys.exit("fetch.py: nothing says who is in the test set")
    for word, people in said.items():
        (to / "others" / word).mkdir(parents=True, exist_ok=True)
        for n, person in enumerate(sorted(people.keys() - tested)[:OTHER_PEOPLE_EACH]):
            samples, rate = soundfile.read(io.BytesIO(people[person]), dtype="int16")
            soundfile.write(to / "others" / word / f"{n}.wav", samples, rate, subtype="PCM_16")


def fetch_alone(to: Path) -> None:
    """Writes to/alone/SET/WORD and to/agreeing/SET/WORD/SPLIT-N.wav, of the first recordings of each word."""
    for name, split, archive, words in ALONE:
        wanted = dict.fromkeys(words.split(), 0)
        request = urllib.request.Request(SPOKEN.format(split, archive), headers={"User-Agent": "dataset-fetch"})
        with urllib.request.urlopen(request, timeout=60) as raw, tarfile.open(fileobj=raw, mode="r|gz") as clips:
            for member in clips:
                word = Path(member.name).name.partition("_common_voice_")[0]
                if word > max(wanted):
                    break
                if not member.isfile() or word not in wanted or wanted[word] == (ANSWERS_EACH if word in ANSWERS else SOUNDALIKES_EACH):
                    continue
                samples, rate = soundfile.read(io.BytesIO(clips.extractfile(member).read()), dtype="float32", always_2d=True)
                (to / name / word).mkdir(parents=True, exist_ok=True)
                file = to / name / word / f"{split}-{wanted[word]:03}.wav"
                soundfile.write(file, soxr.resample(samples.mean(axis=1), rate, RATE), RATE, subtype="PCM_16")
                wanted[word] += 1


def main() -> None:
    args = sys.argv[1:]
    pin = "--pin" in args
    to = Path([a for a in args if not a.startswith("--")][0])
    to.mkdir(parents=True, exist_ok=True)
    if "--others" in args:
        fetch_others(to)
        return
    clips: list[dict] = []
    with ThreadPoolExecutor(8) as pool:
        for name, dataset, config, split, where, most, offsets in SETS:
            for offset in offsets:
                found = rows(dataset, config, split, where, most, offset)
                clips += pool.map(lambda row, name=name, split=split: fetch(to, name, split, row), found)
        for batch in itertools.batched((c for c in json.loads(PINS.read_text()) if "id" in c), 40):
            found = {row["row"]["id"]: row for row in rows(TURNS, "default", "train", " OR ".join(f"\"id\"='{c['id']}'" for c in batch), 100)}
            clips += pool.map(lambda c, found=found: fetch(to, c["set"], "train", found[c["id"]]) | {"id": c["id"]}, batch)
    if pin:
        PINS.write_text("[\n" + ",\n".join(json.dumps(c, ensure_ascii=False) for c in clips) + "\n]\n")
    elif clips != json.loads(PINS.read_text()):
        sys.exit("fetch.py: the recordings aren't the ones in clips.json, so the scores wouldn't compare")
    fetch_words(to)
    fetch_alone(to)
    print(f"{len(clips)} recordings in {to}, and {PEOPLE_EACH} people saying each word")


if __name__ == "__main__":
    main()
