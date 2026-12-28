# /// script
# requires-python = ">=3.11"
# dependencies = ["jiwer", "whisper-normalizer", "pytest"]
# ///
"""uv run --script test_score.py, or uv run --with jiwer --with whisper-normalizer -m pytest test_score.py"""

import json
import unittest
from pathlib import Path

from whisper_normalizer.english import EnglishTextNormalizer

from score import Clip, Rs, Scorer, Tally, interval, summed, total

HERE = Path(__file__).parent
SAID = "Most of his subjects were found in Devon and Cornwall."
FILE = "australian-730.wav"


class ScorerTest(unittest.TestCase):
    def setUp(self) -> None:
        self.scorer = Scorer({FILE: {"names": ["Devon", "Cornwall"]}}, EnglishTextNormalizer())

    def score(self, heard: str) -> Clip:
        return self.scorer.score(FILE, SAID, heard)

    def test_a_misheard_name_is_a_name_wrong(self) -> None:
        c = self.score("Most of his subjects were found in Devin and Cornwall.")
        self.assertEqual((1, 2), (c.tallies["names"].wrong, c.tallies["names"].words))
        self.assertEqual((0, 8), (c.tallies["other"].wrong, c.tallies["other"].words))

    def test_a_misheard_ordinary_word_is_not_a_name(self) -> None:
        c = self.score("Most of his objects were found in Devon and Cornwall.")
        self.assertEqual(0, c.tallies["names"].wrong)
        self.assertEqual(1, c.tallies["other"].wrong)

    def test_a_name_heard_as_two_words_is_blamed_on_the_name(self) -> None:
        c = self.score("Most of his subjects were found in Devon and Corn Wall.")
        self.assertEqual(2, c.tallies["names"].wrong)
        self.assertEqual(0, c.tallies["other"].wrong)

    def test_a_word_inserted_among_ordinary_ones_is_ordinary(self) -> None:
        c = self.score("Most of all his subjects were found in Devon and Cornwall.")
        self.assertEqual((0, 1), (c.tallies["names"].wrong, c.tallies["other"].wrong))

    def test_nothing_heard_is_every_word_wrong(self) -> None:
        c = self.score("")
        self.assertEqual(10, c.wrong())

    def test_the_kinds_add_up_to_the_word_error_rate(self) -> None:
        import jiwer

        plain = EnglishTextNormalizer()
        heard = "Most of the subjects were found in Devin an Corn wall"
        self.assertAlmostEqual(jiwer.wer(plain(SAID), plain(heard)), total([self.score(heard)]).share())

    def test_a_tag_not_in_its_sentence_fails(self) -> None:
        scorer = Scorer({FILE: {"names": ["Dorset"]}}, EnglishTextNormalizer())
        with self.assertRaises(ValueError):
            scorer.score(FILE, SAID, SAID)

    def test_every_committed_tag_is_in_its_sentence(self) -> None:
        clips = {c["file"]: c["text"] for c in json.loads((HERE / "clips.json").read_text()) if "text" in c}
        scorer = Scorer(json.loads((HERE / "names.json").read_text()), EnglishTextNormalizer())
        for file in scorer.tags:
            scorer.score(file, clips[file], clips[file])

    def rs(self, said: str, heard: str) -> tuple[Tally, Tally]:
        scorer = Scorer({}, EnglishTextNormalizer(), (HERE / "unsounded_r.txt").read_text().split())
        rs = scorer.score(FILE, said, heard).rs["other"]
        return summed(rs.dropped.values()), summed(rs.rest.values())

    def test_a_word_with_an_unsounded_r_is_counted_apart(self) -> None:
        self.assertEqual((Tally(2, 1), Tally(3, 0)), self.rs("The market is very dark.", "The market is very duck."))
        self.assertEqual((Tally(2, 0), Tally(3, 1)), self.rs("The market is very dark.", "The market is ferry dark."))

    def test_a_last_r_is_sounded_before_a_vowel(self) -> None:
        self.assertEqual((Tally(0, 0), Tally(2, 0)), self.rs("Far away", "Far away"))
        self.assertEqual((Tally(1, 0), Tally(1, 0)), self.rs("Far down", "Far down"))
        self.assertEqual((Tally(1, 0), Tally(1, 0)), self.rs("Dark apples", "Dark apples"))

    def test_a_word_added_has_no_r_to_blame(self) -> None:
        self.assertEqual((Tally(1, 0), Tally(1, 0)), self.rs("The market", "The big market"))

    def test_the_rest_are_weighted_to_be_as_long(self) -> None:
        rs = Rs({3: Tally(1, 0), 6: Tally(3, 0)}, {3: Tally(100, 10), 6: Tally(10, 5), 9: Tally(10, 10)})
        self.assertAlmostEqual((0.1 + 3 * 0.5) / 4, rs.as_long())

    def test_every_word_with_an_unsounded_r_has_an_r_and_is_said(self) -> None:
        plain = EnglishTextNormalizer()
        said = {w for c in json.loads((HERE / "clips.json").read_text()) if "text" in c for w in plain(c["text"]).split()}
        words = (HERE / "unsounded_r.txt").read_text().split()
        self.assertEqual([], [w for w in words if "r" not in w or w not in said])

    def test_the_interval_holds_the_share(self) -> None:
        clips = [self.score(SAID), self.score("Most of his objects were found in Devin and Cornwall.")]
        low, high = interval(clips)
        self.assertLessEqual(low, total(clips).share())
        self.assertGreaterEqual(high, total(clips).share())


if __name__ == "__main__":
    unittest.main()
