# Accuracy

How well the models that Slop Voice installs hear, on open recordings. It runs
on a machine with the models, not in CI:

```sh
slop-voice/engines/onnx.sh && slop-voice/engines/whisper.sh
slop-voice model install listen-gpu     # or listen-cpu
cd slop-voice
uv run accuracy/fetch.py /tmp/clips     # 90 MB
SLOP_VOICE_ACCURACY=/tmp/clips go test ./internal/cli -run "Accuracy|EnginesKeep" -v -count=1
uv run accuracy/score.py /tmp/clips
```

`SLOP_VOICE_ACCURACY_DEVICE=cpu` scores `listen-cpu`. Run it before changing an
engine's version, a model or a threshold's default.

| Test | Hears | Asks |
| --- | --- | --- |
| words | 35 sentences read by Australians, in quiet and with four others talking 10 dB below | under 5% of words wrong in quiet, under 15% in noise |
| turns | 200 real and 100 made turns, finished or not, some with an "um" in them or at the end | at least 75% right of each sort |
| conversation | an unfinished sentence, 1.5 s of thought and more talk, all through | that the thought ends no turn in at least 80% |
| engines keep to themselves | one sentence, while it watches the engine | that the engine opens no network connection and writes no file |
| phrases | `phrases.txt`, commands with fillers, corrections and names | what is heard, and what the user would be asked about |

## What it scored

On 23 December 2026, on a Radeon RX 9070 XT and a Ryzen 7 7800X3D:

| | `listen-gpu` | `listen-cpu` |
| --- | --- | --- |
| words wrong in quiet | 4.5% | 6.0% |
| words wrong in noise | 12.7% | 20.8% |
| a transcript, 95% within, in quiet | 526 ms | 4.6 s |
| a transcript, 95% within, in noise | 476 ms | 3.7 s |

`listen-cpu` misses both targets: its small model is what a processor can keep
up with. Use it where there is no graphics card, and expect to repeat yourself
in noise. The times are from a machine that was busy with other work.

Turn detection was right on 290 of the 300 turns, and 28 of 30 pauses for
thought ended no turn. It takes tens of milliseconds.

The `pause` setting trades haste for whole turns. Someone who says one complete
sentence after another has a turn ended between them now and then, in 556
seconds of talk this often:

| `pause` | turns ended between sentences | pauses for thought kept |
| --- | --- | --- |
| `200ms`, the default | 59 | 28 of 30 |
| `400ms` | 31 | 26 of 30 |
| `600ms` | 16 | 27 of 30 |
| `800ms` | 10 | 28 of 30 |

## How far to trust it

Fillers and corrections come from a synthetic voice, and the Australians read
from a page: we found no open recordings of Australians who talk freely. So
the scores say less about real talk than about reading.

`phrases` needs a recording of each line, a 16-bit mono WAV at any sample
rate, in `/tmp/clips/phrases/<voice>/<line>.wav`. Without them it is skipped.

The recordings are Common Voice 17 (Mozilla, CC0) and Smart Turn's test data
(Daily, CC BY 4.0).
