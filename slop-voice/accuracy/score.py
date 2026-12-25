# /// script
# requires-python = ">=3.11"
# dependencies = ["jiwer", "whisper-normalizer"]
# ///
"""Scores what TestAccuracyOfWords heard: uv run score.py DIRECTORY [--errors]

The share of words that are wrong, after OpenAI's normaliser for Whisper, which
makes one of "colour" and "color" or "twenty" and "20". Exits 1 above a target.

It also splits the words wrong into names (of people, places, organisations,
brands and works), terms (foreign or specialist words that a reader may not
know either) and the rest, by names.json. --errors lists every clip with one.
"""

import json
import random
import sys
from collections.abc import Callable, Iterable
from dataclasses import dataclass, field
from pathlib import Path

import jiwer
from whisper_normalizer.english import EnglishTextNormalizer

TARGETS = {"quiet": 0.05, "noise": 0.15}
HERE = Path(__file__).parent
KINDS = ("names", "terms", "other")
RESAMPLES = 2000


@dataclass
class Tally:
    words: int = 0
    wrong: int = 0

    def add(self, other: "Tally") -> None:
        self.words += other.words
        self.wrong += other.wrong

    def share(self) -> float:
        return self.wrong / self.words if self.words else 0.0


@dataclass
class Clip:
    said: str
    heard: str
    tallies: dict[str, Tally] = field(default_factory=lambda: {k: Tally() for k in KINDS})

    def wrong(self) -> int:
        return sum(t.wrong for t in self.tallies.values())


class Scorer:
    """Counts each said word as right or wrong, and the kind of word it is."""

    def __init__(self, tags: dict[str, dict[str, list[str]]], plain: Callable[[str], str]):
        self.tags = tags
        self.plain = plain

    def kinds(self, file: str, words: list[str]) -> list[str]:
        kinds = ["other"] * len(words)
        for kind in ("terms", "names"):
            for phrase in self.tags.get(file, {}).get(kind, []):
                tagged = self.plain(phrase).split()
                found = False
                for i in range(len(words) - len(tagged) + 1):
                    if words[i : i + len(tagged)] == tagged:
                        kinds[i : i + len(tagged)] = [kind] * len(tagged)
                        found = True
                if not found:
                    raise ValueError(f"{file}: {phrase!r} is not in {' '.join(words)!r}")
        return kinds

    def score(self, file: str, said: str, heard: str) -> Clip:
        ref, hyp = self.plain(said).split(), self.plain(heard).split()
        clip = Clip(said, heard)
        kinds = self.kinds(file, ref)
        for kind in kinds:
            clip.tallies[kind].words += 1
        if not ref:
            clip.tallies["other"].wrong += len(hyp)
            return clip
        wrong = [not hyp] * len(ref)
        inserted: list[int] = []
        for chunk in jiwer.process_words(" ".join(ref), " ".join(hyp)).alignments[0] if hyp else []:
            if chunk.type in ("substitute", "delete"):
                wrong[chunk.ref_start_idx : chunk.ref_end_idx] = [True] * (chunk.ref_end_idx - chunk.ref_start_idx)
            elif chunk.type == "insert":
                inserted += [chunk.ref_start_idx] * (chunk.hyp_end_idx - chunk.hyp_start_idx)
        for i, w in enumerate(wrong):
            clip.tallies[kinds[i]].wrong += w
        for at in inserted:
            clip.tallies[self.blame(at, kinds, wrong)].wrong += 1
        return clip

    @staticmethod
    def blame(at: int, kinds: list[str], wrong: list[bool]) -> str:
        """An inserted word is a name's when it is beside one, as "Vilas" heard
        as "vee lass" is, and one that is wrong rather than right if both are."""
        beside = [i for i in (at - 1, at) if 0 <= i < len(kinds) and kinds[i] != "other"]
        beside.sort(key=lambda i: not wrong[i])
        return kinds[beside[0]] if beside else "other"


def total(clips: Iterable[Clip], kinds: Iterable[str] = KINDS) -> Tally:
    t = Tally()
    for c in clips:
        for k in kinds:
            t.add(c.tallies[k])
    return t


def interval(clips: list[Clip], kinds: Iterable[str] = KINDS) -> tuple[float, float]:
    """95% of shares of words wrong, resampling whole clips, since one clip's
    errors come together."""
    kinds = tuple(kinds)
    draw = random.Random(0)
    shares = sorted(total(draw.choices(clips, k=len(clips)), kinds).share() for _ in range(RESAMPLES))
    return shares[int(RESAMPLES * 0.025)], shares[int(RESAMPLES * 0.975) - 1]


def report(name: str, clips: list[Clip]) -> tuple[list[str], bool]:
    everything = total(clips)
    target = TARGETS.get(name)
    low, high = interval(clips)
    lines = [
        f"{name}: {everything.share():.1%} of words wrong in {len(clips)} clips (95%: {low:.1%} to {high:.1%})"
        + (f", target {target:.0%}" if target else "")
    ]
    for label, kinds in (("names", ("names",)), ("terms", ("terms",)), ("other words", ("other",)),
                         ("all but names", ("terms", "other"))):
        t = total(clips, kinds)
        low, high = interval(clips, kinds)
        lines.append(f"  {label}: {t.wrong} of {t.words} wrong, {t.share():.1%} (95%: {low:.1%} to {high:.1%}),"
                     f" {t.wrong / everything.wrong if everything.wrong else 0:.0%} of the errors")
    lines.append(f"  clips with no error: {sum(1 for c in clips if not c.wrong())}")
    return lines, target is not None and everything.share() >= target


def main(argv: list[str]) -> int:
    directory = Path(argv[1])
    heard = json.loads((directory / "heard.json").read_text())
    files = {c["text"]: c["file"] for c in json.loads((HERE / "clips.json").read_text()) if c["set"] == "australian"}
    scorer = Scorer(json.loads((HERE / "names.json").read_text()), EnglishTextNormalizer())
    missed = False
    for name in sorted({h["Set"] for h in heard}):
        clips = [scorer.score(files[h["Said"]], h["Said"], h["Heard"]) for h in heard if h["Set"] == name]
        lines, miss = report(name, clips)
        missed |= miss
        print("\n".join(lines))
        if "--errors" in argv:
            for c in clips:
                if c.wrong():
                    kinds = ", ".join(f"{k} {c.tallies[k].wrong}" for k in KINDS if c.tallies[k].wrong)
                    print(f"    [{kinds}] {c.said}\n      heard: {c.heard}")
    return int(missed)


if __name__ == "__main__":
    sys.exit(main(sys.argv))
