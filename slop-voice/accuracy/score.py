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

Then it compares the words with an r that Australians don't sound, as in "Mars",
with the rest: unsounded_r.txt lists them. Such words are longer than the rest,
and long words are wrong more often, so it also gives what the rest would score
if they were as long.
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
LONGEST = 10  # letters, and more counts as this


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
class Rs:
    """The words with an unsounded r, and the rest, by how many letters they have."""

    dropped: dict[int, Tally] = field(default_factory=dict)
    rest: dict[int, Tally] = field(default_factory=dict)

    def add(self, other: "Rs") -> None:
        for mine, theirs in ((self.dropped, other.dropped), (self.rest, other.rest)):
            for letters, tally in theirs.items():
                mine.setdefault(letters, Tally()).add(tally)

    def as_long(self) -> float:
        """The rest's share of words wrong, were they as long as the others."""
        both = {n: t for n, t in self.dropped.items() if n in self.rest}
        words = sum(t.words for t in both.values())
        return sum(t.words * self.rest[n].share() for n, t in both.items()) / words if words else 0.0


def summed(tallies: Iterable[Tally]) -> Tally:
    t = Tally()
    for one in tallies:
        t.add(one)
    return t


@dataclass
class Clip:
    said: str
    heard: str
    rs: dict[str, Rs] = field(default_factory=lambda: {k: Rs() for k in KINDS})
    tallies: dict[str, Tally] = field(default_factory=lambda: {k: Tally() for k in KINDS})

    def wrong(self) -> int:
        return sum(t.wrong for t in self.tallies.values())


class Scorer:
    """Counts each said word as right or wrong, and the kind of word it is."""

    def __init__(self, tags: dict[str, dict[str, list[str]]], plain: Callable[[str], str], unsounded: Iterable[str] = ()):
        self.tags = tags
        self.plain = plain
        self.unsounded = frozenset(unsounded)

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

    def drops_r(self, words: list[str], i: int) -> bool:
        """Before a vowel a last r is sounded after all, as in "far away"."""
        linked = words[i].endswith(("r", "re")) and i + 1 < len(words) and words[i + 1][0] in "aeiou"
        return words[i] in self.unsounded and not linked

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
            if ref[i].isalpha():  # the normaliser makes digits of "four" and "third"
                rs = clip.rs[kinds[i]]
                side = rs.dropped if self.drops_r(ref, i) else rs.rest
                side.setdefault(min(len(ref[i]), LONGEST), Tally()).add(Tally(1, w))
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
    kinds = tuple(kinds)
    return summed(c.tallies[k] for c in clips for k in kinds)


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


def report_rs(clips: list[Clip]) -> list[str]:
    """Counts words left out or misheard, but not words added, which have no r."""
    lines = []
    for label, kinds in (("every word", KINDS), ("all but names", ("terms", "other"))):
        def of(some: Iterable[Clip], kinds: tuple[str, ...] = kinds) -> tuple[Tally, Tally, float]:
            rs = Rs()
            for c in some:
                for k in kinds:
                    rs.add(c.rs[k])
            return summed(rs.dropped.values()), summed(rs.rest.values()), rs.as_long()

        draw = random.Random(0)
        more = sorted(d.share() - as_long for d, _, as_long in
                      (of(draw.choices(clips, k=len(clips))) for _ in range(RESAMPLES)))
        dropped, rest, as_long = of(clips)
        lines.append(f"  unsounded r, {label}: {dropped.wrong} of {dropped.words} wrong, {dropped.share():.1%};"
                     f" the rest {rest.wrong} of {rest.words}, {rest.share():.1%}, or {as_long:.1%} if as long:"
                     f" {(dropped.share() - as_long) * 100:+.1f} points"
                     f" (95%: {more[int(RESAMPLES * 0.025)] * 100:+.1f} to {more[int(RESAMPLES * 0.975) - 1] * 100:+.1f})")
    return lines


def main(argv: list[str]) -> int:
    directory = Path(argv[1])
    heard = json.loads((directory / "heard.json").read_text())
    files = {c["text"]: c["file"] for c in json.loads((HERE / "clips.json").read_text()) if c["set"] == "australian"}
    scorer = Scorer(json.loads((HERE / "names.json").read_text()), EnglishTextNormalizer(),
                    (HERE / "unsounded_r.txt").read_text().split())
    missed = False
    for name in sorted({h["Set"] for h in heard}):
        clips = [scorer.score(files[h["Said"]], h["Said"], h["Heard"]) for h in heard if h["Set"] == name]
        lines, miss = report(name, clips)
        missed |= miss
        print("\n".join(lines + report_rs(clips)))
        if "--errors" in argv:
            for c in clips:
                if c.wrong():
                    kinds = ", ".join(f"{k} {c.tallies[k].wrong}" for k in KINDS if c.tallies[k].wrong)
                    print(f"    [{kinds}] {c.said}\n      heard: {c.heard}")
    return int(missed)


if __name__ == "__main__":
    sys.exit(main(sys.argv))
