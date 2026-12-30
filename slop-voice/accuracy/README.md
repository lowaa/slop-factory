# Accuracy

How well the models that Slop Voice installs hear, on open recordings. It runs
on a machine with the models, not in CI:

```sh
slop-voice/engines/onnx.sh && slop-voice/engines/whisper.sh
slop-voice model install listen-gpu     # or listen-cpu
cd slop-voice
uv run accuracy/fetch.py /tmp/clips     # 380 MB
SLOP_VOICE_ACCURACY=/tmp/clips go test ./internal/cli -run "Accuracy|EnginesKeep" -v -count=1
uv run accuracy/score.py /tmp/clips
node --experimental-strip-types accuracy/distance.ts /tmp/clips
```

`SLOP_VOICE_ACCURACY_DEVICE=cpu` scores `listen-cpu`. Run it before changing an
engine's version, a model or a threshold's default.

`score.py` splits the words wrong into names of people, places, organisations,
brands and works, terms (foreign or specialist words, which a reader may not
know either) and the rest, by the words `names.json` tags in each sentence.
`--errors` lists each sentence with a word wrong, and what was heard. It also compares
[words with an r that Australians don't sound](#words-with-an-unsounded-r) with the rest.
`uv run --script accuracy/test_score.py` tests it.

To choose how sure a model has to be of an order, use other people than the tests above
do, or they judge themselves. `--others` gets 300 for each of seven words (2.4 GB to
download):

```sh
uv run accuracy/fetch.py --others /tmp/clips
SLOP_VOICE_ACCURACY=/tmp/clips SLOP_VOICE_ACCURACY_MODEL=parakeet-ultra go test ./internal/cli -run SurenessOfAnOrder -v -count=1
```

To compare another model, `candidates.yaml` has a few, which
`SLOP_VOICE_ACCURACY_MODEL` names:

```sh
slop-voice --config accuracy/candidates.yaml model install whisper-large-v3
SLOP_VOICE_ACCURACY=/tmp/clips SLOP_VOICE_ACCURACY_MODEL=whisper-large-v3 go test ./internal/cli -run AccuracyOfWords -v -count=1
```

A model that Slop Voice has no engine for can be compared too. Serve it on this machine
with an API like OpenAI's, and only the words test hears it:

```sh
SLOP_VOICE_ACCURACY=/tmp/clips SLOP_VOICE_ACCURACY_MODEL=<its name there> \
  SLOP_VOICE_ACCURACY_ENDPOINT=http://127.0.0.1:8000/v1 \
  go test ./internal/cli -run AccuracyOfWords -v -count=1
```

| Test | Hears | Asks |
| --- | --- | --- |
| words | 335 sentences read by Australians, in quiet and with four others talking 10 dB below | under 5% of words wrong in quiet, under 15% in noise |
| a soft voice | 30 recordings made as quiet as -35 dB, with nothing to raise them. The words test has them too | that all are noticed |
| turns | 200 real and 100 made turns, finished or not, some with an "um" in them or at the end | at least 75% right of each sort |
| conversation | an unfinished sentence, 1.5 s of thought and more talk, all through | that the thought ends no turn in at least 80% |
| sentences | 396 requests to an assistant, of one sentence or more, and the 335 sentences, at five settings of `pause` | nothing: it shows how many become several prompts, and how many ends are noticed late |
| interruptions | a voice over a reply, and a reply, a room and noise alone, at each sensitivity | nothing: it shows what gets through |
| stop over a reply | "stop" said by 150 people over a reply, at five levels and with two of echo, and the echo of 88 replies, all through or in patches | that 80% at -30 dB or louder end the reply, and no more false stops than below |
| an early stop | the same 150 people 1 to 2.5 s into a reply that says "stop" too, and again 1.5 to 2 s later, and the echo of 80 replies that say it two or three times | that 88% end one that says it later on at the first try, that 25% end one that starts with it at the first or second, and that no echo does |
| a reply's own "stop" | the same 150 people 1.5 and 2 s into a reply that starts with "stop", when it is known when that was played, and the echo in patches of 24 replies that say it more than once, cut in six ways, up to 1 s late | that 80% end it at the first try, and that no more echoes do than was measured, give or take chance |
| how sure of an order | 300 other people say "stop" and five other words over a reply, and the echo in patches of 48 other replies, cut in four ways at three levels | nothing: it shows how sure the model is of what it writes down as an order |
| engines keep to themselves | one sentence, while it watches the engine | that the engine opens no network connection and writes no file |
| scraps | 150 ms to a second cut from the middle of a sentence, and silence, hiss and taps | that at most 3 of 60 up to 300 ms are sent, "stop" aside, never a stock phrase, and nothing that isn't speech |
| length of speech | the scraps up to 700 ms and the single words | nothing: it shows how much speech the detector finds in each. It needs no transcriber |
| whole sentences | 200 sentences, as recorded and at -42 dB | that none that is one turn is held back |
| one word | 150 people each say "yes", "no", "stop" and "go", and four words that are no answer. "Stop" is also said with others talking | that 80% of the first four are sent, at most 5% of the others, and none of the first four as "yes", "no", "stop", "cancel" or "start". With others talking, that 70% are sent |
| short commands | 12 of Kokoro's voices say thirteen commands, and "Thank you" | that all of two words or more are sent, none of them as "Stop", and "Thank you" isn't |
| a voice further away | 14 people, each with someone 10 to 25 dB quieter, in turns with them and all through | nothing: `distance.ts` then counts whom the page holds back |
| an answer | 28 of Kokoro's voices say "Send", at four speeds, and people say it and what sounds like it in the middle of a sentence | that 35% of the answers count, and at most 2% of all that isn't "send" does |
| a "yes" | 150 people say "yes", others say it in the middle of a sentence, and so do people "yet", "yellow", "no" and other words | that 80% of those said alone count with Parakeet and 30% with any other model, and at most 1% of the other words do |
| phrases | `phrases.txt`, commands with fillers, corrections and names | what is heard, and what the user would be asked about |

## What it scored

On 23 December 2026, on a Radeon RX 9070 XT and a Ryzen 7 7800X3D:

| of 35 sentences | `listen-gpu` | `listen-cpu` |
| --- | --- | --- |
| words wrong in quiet | 4.5% | 6.0% |
| words wrong in noise | 12.7% | 20.8% |
| words wrong at -35 dB, in quiet | 4.5% | not tried |
| a transcript, 95% within, in quiet | 526 ms | 4.6 s |
| a transcript, 95% within, in noise | 476 ms | 3.7 s |

`listen-cpu` misses both targets: its small model is what a processor can keep
up with. Use it where there is no graphics card, and expect to repeat yourself
in noise. The times are from a machine that was busy with other work.

On 24 December 2026, with 300 more sentences by other Australians, `listen-gpu`:

| of 335 sentences | words wrong | 95% sure it is within | a transcript, 95% within |
| --- | --- | --- | --- |
| in quiet | 7.1%, **over the 5% target** | 5.9% to 8.3% | 181 ms |
| in noise | 14.3% | 11.9% to 17.2% | 207 ms |
| at -35 dB, in quiet | 7.2% | 6.1% to 8.4% | 181 ms |

So the 35 were easier than most. Many of the errors are in names of people and
places, but not all: "Bedbugs drop from the higher bunks" became "Pet bugs drop
from the higher bones". 200 of the 335 had no error in quiet.

### Names, and bigger models

On 25 December 2026, on the same machine and the same 335 sentences, each model
once. The models are those of [candidates.yaml](candidates.yaml), with the one
`listen-gpu` installs first. Words wrong, and what it is 95% sure to be within:

|  | in quiet, target 5% | in noise, target 15% | at -35 dB, in quiet |
| --- | --- | --- | --- |
| `whisper-large-v3-turbo`, as shipped | 7.1% (6.0 to 8.2) | 14.3% (11.9 to 17.0) | 7.2% (6.0 to 8.3) |
| the same, 5 beams | 7.0% (5.9 to 8.2) | 13.4% (11.1 to 15.9) | 6.9% (5.8 to 8.1) |
| `whisper-large-v3-turbo-q8` | 7.2% (6.1 to 8.4) | 15.8% (12.3 to 20.4) | 7.3% (6.2 to 8.5) |
| `whisper-large-v3-turbo-f16` | 7.0% (5.9 to 8.2) | 14.7% (11.9 to 17.9) | 7.2% (6.0 to 8.3) |
| `whisper-large-v3-q5` | 6.4% (5.2 to 7.5) | 12.9% (10.6 to 15.2) | 6.2% (5.1 to 7.5) |
| the same, 5 beams | 6.3% (5.2 to 7.5) | 12.2% (10.0 to 14.5) | 6.1% (5.0 to 7.3) |
| `whisper-large-v3` | 6.4% (5.2 to 7.6) | 12.9% (10.6 to 15.1) | 6.0% (5.0 to 7.2) |

**None is under 5% in quiet.** Compared sentence by sentence with the shipped
one, less compression changes nothing that shows. The full model has 0.7 points
fewer words wrong in quiet (95%: 1.5 fewer to 0.1 more), compressed or not. With
5 beams it has 2.2 fewer in noise (0.4 to 4.0 fewer), and still 0.7 in quiet.

Names are 275 of the 3440 words, 8%, and over 40% of the errors in quiet:

|  | names, in quiet | in noise | at -35 dB | all but names, in quiet | in noise | at -35 dB | errors that are names', in quiet | in noise | at -35 dB |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `whisper-large-v3-turbo`, as shipped | 39.3% | 58.9% | 40.7% | 4.3% | 10.5% | 4.3% | 44% | 33% | 45% |
| the same, 5 beams | 40.7% | 55.6% | 40.0% | 4.1% | 9.7% | 4.0% | 46% | 33% | 46% |
| `whisper-large-v3-turbo-q8` | 40.7% | 72.7% | 40.4% | 4.3% | 10.9% | 4.4% | 45% | 37% | 44% |
| `whisper-large-v3-turbo-f16` | 40.0% | 65.1% | 40.0% | 4.2% | 10.3% | 4.3% | 45% | 35% | 45% |
| `whisper-large-v3-q5` | 33.8% | 48.4% | 32.7% | 4.0% | 9.8% | 3.9% | 42% | 30% | 42% |
| the same, 5 beams | 33.5% | 46.5% | 34.2% | 4.0% | 9.2% | 3.6% | 42% | 31% | 45% |
| `whisper-large-v3` | 33.1% | 49.1% | 33.8% | 4.1% | 9.7% | 3.6% | 41% | 30% | 45% |

So all but names is under 5% in quiet with every model, the shipped one too. Its
4.3% is 95% sure to be within 3.3% to 5.3%.

What each costs:

|  | download | graphics memory | in quiet: half, 95% within | in noise | at -35 dB |
| --- | --- | --- | --- | --- | --- |
| `whisper-large-v3-turbo`, as shipped | 574 MB | 0.9 GB | 209, 334 ms | 186, 242 ms | 185, 211 ms |
| the same, 5 beams | 574 MB | 0.9 GB | 328, 387 ms | 322, 400 ms | 248, 296 ms |
| `whisper-large-v3-turbo-q8` | 874 MB | 1.2 GB | 222, 287 ms | 187, 288 ms | 188, 317 ms |
| `whisper-large-v3-turbo-f16` | 1.6 GB | 1.8 GB | 275, 310 ms | 245, 291 ms | 223, 286 ms |
| `whisper-large-v3-q5` | 1.1 GB | 1.8 GB | 505, 573 ms | 424, 504 ms | 466, 538 ms |
| the same, 5 beams | 1.1 GB | 2.1 GB | 384, 506 ms | 389, 500 ms | 386, 477 ms |
| `whisper-large-v3` | 3.1 GB | 3.7 GB | 455, 539 ms | 431, 524 ms | 403, 466 ms |

The memory is the most the engine's own process held. `listen-gpu` asks
for 2 GB to spare: the compressed full model just fits, and with 5 beams doesn't.
The machine was busy with other work, more in some runs than in others, so only
large differences between the times mean anything. Beams were tried with
`--beam-size 5` added to the engine's arguments. Slop Voice has no setting for it.

Decided on these figures, on 25 December 2026:

- **The target stays at under 5% of all words wrong in quiet, names included, and is
  missed.**
  Leaving names out would make a pass of it with nothing heard better. The figure
  for all but names is given beside it.
- **`listen-gpu` keeps `whisper-large-v3-turbo`,** with no second preset for the full
  model: that misses the target too, for twice the memory and a longer wait. Since
  28 December it can be [installed and offered beside it](../README.md#two-whispers-to-choose-from).

### Other makers' models

On 28 December 2026, on the same machine with nothing else running, the same 335
sentences, each model once. OpenAI has published no Whisper since large-v3-turbo, of
October 2024. The others are among the best on the
[Open ASR Leaderboard](https://huggingface.co/spaces/hf-audio/open_asr_leaderboard) of
23 December 2026 that may be used commercially, need no other machine and have a file
for an engine that runs on this card. Words wrong, and what it is 95% sure to be within:

|  | in quiet, target 5% | in noise, target 15% | at -35 dB, in quiet | names, in quiet | in noise | all but names, in quiet | in noise |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `whisper-large-v3-turbo`, as shipped | 7.1% (6.0 to 8.2) | 14.3% (11.9 to 17.0) | 7.2% (6.0 to 8.3) | 39.3% | 58.9% | 4.3% | 10.5% |
| `whisper-large-v3-q5` | 6.4% (5.2 to 7.5) | 12.9% (10.6 to 15.2) | 6.2% (5.1 to 7.5) | 33.8% | 48.4% | 4.0% | 9.8% |
| TheWhisper turbo, `thewhisper-turbo-q5` | 5.3% (4.3 to 6.3) | 8.8% (7.3 to 10.4) | 5.3% (4.4 to 6.3) | 34.2% | 48.4% | 2.7% | 5.4% |
| the same, `thewhisper-turbo-q8` | 5.2% (4.3 to 6.2) | 9.3% (7.7 to 11.1) | 5.3% (4.3 to 6.3) | 33.8% | 48.4% | 2.7% | 5.9% |
| Cohere Transcribe 2, Q5_K_M | **3.7%** (2.9 to 4.6) | 5.6% (4.3 to 7.0) | 3.8% (3.0 to 4.7) | 26.9% | 33.8% | 1.7% | 3.1% |
| Cohere Transcribe 2 Nano, Q8_0 | **4.6%** (3.7 to 5.6) | 8.4% (6.9 to 10.0) | 4.5% (3.6 to 5.5) | 29.8% | 42.5% | 2.4% | 5.5% |
| Qwen3-ASR 1.7B, Q5_K_M | **4.4%** (3.5 to 5.5) | 7.3% (5.9 to 8.7) | 4.6% (3.6 to 5.6) | 28.4% | 34.9% | 2.4% | 4.9% |
| Parakeet Ultra 0.6B, Q8_0 | **4.6%** (3.7 to 5.5) | 7.5% (6.1 to 8.9) | 4.6% (3.7 to 5.6) | 31.3% | 37.5% | 2.3% | 4.9% |

Compared sentence by sentence, every one of the last six has fewer words wrong than the
shipped one at all three levels, beyond chance.

|  | maker, licence | engine | download | graphics memory | in quiet: half, 95% within | in noise | takes names to expect | says how sure it is |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `whisper-large-v3-turbo` | OpenAI, MIT | whisper.cpp | 574 MB | 0.9 GB | 171, 181 ms | 172, 203 ms | yes | yes |
| `whisper-large-v3-q5` | OpenAI, MIT | whisper.cpp | 1.1 GB | 1.8 GB | 322, 383 ms | 324, 389 ms | yes | yes |
| TheWhisper turbo, q5 | TheStage AI, CC BY 4.0 | whisper.cpp | 574 MB | 0.9 GB | 172, 182 ms | 172, 184 ms | yes | yes |
| the same, q8 | TheStage AI, CC BY 4.0 | whisper.cpp | 874 MB | 1.2 GB | 173, 184 ms | 173, 189 ms | yes | yes |
| Cohere Transcribe 2 | Cohere, Apache-2.0 | transcribe.cpp | 1.7 GB | 1.6 GB | 147, 176 ms | 150, 178 ms | no | no |
| Cohere Transcribe 2 Nano | Cohere, Apache-2.0 | transcribe.cpp | 528 MB | 0.6 GB | 94, 112 ms | 94, 112 ms | no | no |
| Qwen3-ASR 1.7B | Alibaba, Apache-2.0 | transcribe.cpp | 1.5 GB | 1.8 GB | 162, 205 ms | 159, 196 ms | yes | no |
| Parakeet Ultra 0.6B | Moondream, from NVIDIA's, CC BY 4.0 | transcribe.cpp | 740 MB | 0.7 GB | 79, 88 ms | 79, 88 ms | yes | yes |

[transcribe.cpp](https://github.com/handy-computer/transcribe.cpp) 0.6.0 (MIT) is built on
ggml, as whisper.cpp is, and used this card through Vulkan with nothing else to install.
Slop Voice has had [an adapter for it](#parakeet-ultra) since that day. Only the Whispers were given the vocabulary. How sure
an engine is decides what the page [asks about](../README.md#what-to-ask-about) and
whether a short "stop" counts, so a model that doesn't say needs another rule for those.

The recordings are from Common Voice, which any of these models may have been trained
on: 300 of the 335 are from the part meant for training. On the other 35 the order is
much the same, but for the full Whisper: 4.5% of words wrong in quiet for turbo, 5.4%
for the full model, 3.6% for TheWhisper turbo, 2.7% for both of Cohere's, 3.3% for
Qwen3-ASR and 3.9% for Parakeet Ultra. That is too few to tell them apart. The
leaderboard, some of whose recordings are secret, has all of them ahead of OpenAI's too.

TheStage AI has no files for whisper.cpp. The two tried are other people's conversions of
its release of 1 December 2026. They score alike, which suggests that both are faithful.

The full Whisper was also given the tests of scraps, single words, short commands, whole
sentences, and "stop" over a reply, on 28 December 2026, with turbo beside it for the
last. It passes all but the last. It hears a person's "stop" as often, 93 to 99 of 100,
but takes more of a reply's own echo for one: 24 times in the nine sets of replies there,
and turbo 11. Most are in echoes as patches, which no phone has been seen to leave. Each
transcript takes 0.15 s longer, so a "stop" does too.

TheWhisper turbo took 101 of those echoes for an order, mostly as "Be quiet", which is in
the hint for short orders and which nobody said. It heard a person's "stop" as often as
turbo, but for the quietest: 85 of 100, and turbo 92. So it can't stand in for turbo
until that hint is changed for it.

### Parakeet Ultra

`parakeet-ultra` can be [chosen beside turbo](../README.md#parakeet-a-further-choice). On
28 December 2026 it was given every test here that needs a transcriber, through its own
adapter, and turbo was given them again beside it. **It passes all but one,** [an early
"stop"](#what-comes-before-a-short-sound), so `listen-gpu` keeps turbo.

|  | `parakeet-ultra` | `whisper-large-v3-turbo` |
| --- | --- | --- |
| words wrong in quiet, target 5% | **4.6%** (3.7 to 5.5) | 7.1% (6.0 to 8.2) |
| in noise, target 15% | 7.5% (6.1 to 8.9) | 14.3% (11.9 to 17.0) |
| at -35 dB, in quiet | 4.6% (3.7 to 5.6) | 7.2% (6.0 to 8.3) |
| a transcript in quiet: half, 95% within | 33, 41 ms, or 46, 118 ms on a busier machine | 171, 181 ms |
| scraps up to 300 ms sent, of 360 | 0 | 5 |
| "yes", "no", "stop" and "go" sent, of 100 each | 95, 94, 89, 82 | 95, 97, 95, 91 |
| "stop" with others talking | 81 | 98 |
| "up", "down", "left" and "off" sent, of 400 | 2 | 2 |
| short commands of two words or more sent, of 204 | 203 | 203 |
| "stop" over a reply, at -13 to -30 dB, target 80 of 100 | 91 to 97 | 93 to 99 |
| the same, at -35 dB | 75 | 92 |
| echoes taken for an order there, nine sets | 2 | 11 |
| an early "stop", 1 to 2.5 s into a reply that says it later on, target 88 of 100 | **83, 79**, 90, **86, missed** | 96 to 99 |
| in one that starts with it, 1 to 2.5 s in, target 25 of 100 | 65, 66, 85, 85 | 49, 41, 87, 96 |
| echoes taken for an order there, 80 replies | 0 | 0 |
| over a reply's own "stop", 1.5 and 2 s in, target 80 of 100 | 81, 89 | 95, 98 |
| echoes that ended a reply there, of 576 | 0 | 20 |

The rows about "stop" over a reply are of 29 December 2026, with the scale for
[a word said alone](#a-word-said-alone) and [less of what comes before the
word](#what-comes-before-a-short-sound). Parakeet's are of 150 people. Turbo's are of 100,
from before `fetch.py` got 50 more, so a few in 100 between them mean little.

The hint for short orders goes to it as names to expect do, which only makes it
favour a word that it has begun to hear. With it 0 to 2 more of 100 people's "stop" were
heard over a reply, and one more alone. Nothing got worse.

**On a processor** it does as well: 4.6% of words wrong in quiet, 7.4% in noise and 4.7%
at -35 dB, of the same 335 sentences. Half the transcripts took 236 ms and 95% were within
353 ms, with 6 threads on a machine busy with other work. `listen-cpu` had 6.0%
and 20.8% of 35 sentences wrong, and 95% within 4.6 s.

### How sure Parakeet is

What transcribe.cpp gives for each token of Parakeet's isn't a probability but how little
the model wavered among all 8193 it chooses from: 0.92 when two are as likely as each
other. No limit here would ever doubt that. Slop Voice turns it into 1 over how many
equally likely tokens would be as uncertain, 0.5 for those two, and a word is as sure as
the least sure of its tokens. On 28 December 2026, of the words of the 335 sentences, in
quiet and in noise, so many in 100 were right:

| how sure | Parakeet | `whisper-large-v3-turbo` |
| --- | --- | --- |
| 0.1 to 0.25 | 16 | 23 |
| 0.25 to 0.4 | 39 | 40 |
| 0.4 to 0.5 | 46 | 54 |
| 0.5 to 0.6 | 73 | 69 |
| 0.6 to 0.7 | 76 | 73 |
| 0.7 to 0.8 | 83 | 83 |
| 0.8 to 0.9 | 86 | 87 |
| 0.9 to 0.97 | 90 | 94 |
| above 0.97 | 99 | 97 |

So in a sentence the limits mean the same for both. Parakeet's tells right from wrong
better: of a right word and a wrong one, the right one is the surer 92 times in 100 in
quiet and 93 in noise, and with turbo 84 and 83.

### A word said alone

Parakeet is less sure of one than it need be. Of 100 people's "stop", with the hint for
short orders, so many were written down as "stop" and at least so sure:

|  | any | 0.25 | 0.6 | 0.9 |
| --- | --- | --- | --- | --- |
| Parakeet, in quiet | 94 | 93 | 78 | 1 |
| Parakeet, others talking | 86 | 82 | 66 | 3 |
| turbo, in quiet | 100 | 98 | 97 | 52 |
| turbo, others talking | 98 | 98 | 91 | 15 |

An order over a reply that echoes, or that says the word too, has to be 0.6 sure, and one
that is said again 0.9 (`sureOrder` and `surelySaid`). Whisper needs that: it takes scraps of
other words for "stop". Parakeet doesn't. `TestSurenessOfAnOrder`, on 29 December 2026, had
people, replies and voices that no other test has:

| written down as an order, and at least so sure | any | 0.25 | 0.5 | 0.6 | 0.9 |
| --- | --- | --- | --- | --- | --- |
| echoes of other words, of 2867 sounds: Parakeet | **0** | 0 | 0 | 0 | 0 |
| the same: turbo | 111 | 62 | 38 | 34 | 14 |
| echoes of the reply's own order: Parakeet | 50 | 37 | 14 | 11 | 1 |
| the same: turbo | 377 | 276 | 193 | 154 | 57 |
| "up", "off", "go", "down" and "left", of 1500: Parakeet | 0 | 0 | 0 | 0 | 0 |
| the same: turbo | 58 | 39 | 24 | 16 | 5 |
| "stop" at -16 dB, too short to end the reply by itself, of 300 people: Parakeet | 189 | 180 | 160 | 142 | 11 |
| the same: turbo | 252 | 252 | 241 | 234 | 112 |

So Parakeet has a scale for a word said alone (`alone` in `internal/transcribecpp/sure.go`):
0.25 counts as 0.6, and 0.5 as 0.9, with straight lines between. It is only for orders over a
reply, and for [an answer that the page waits for](#an-unsure-send). What is asked about, and what is held back as brief, go by what it said. The 0.25
that is enough while a reply comes back clean is then 0.1 by its own account.

How that was chosen, on 100 of those people, with other replies than the tests have. How many
ended the reply at the first try, and how many more at the second:

|  | no scale | 0.4 and 0.75 | 0.25 and 0.5 |
| --- | --- | --- | --- |
| a reply that says it later on, at 1 s | 60 + 1 | 72 + 0 | 75 + 0 |
| at 2 s | 65 + 2 | 73 + 2 | 73 + 2 |
| at 2.5 s | 55 + 2 | 68 + 1 | 73 + 0 |
| one that starts with it, at 1 s | 13 + 0 | 13 + 4 | 13 + 20 |
| at 1.5 s | 18 + 2 | 18 + 20 | 18 + 33 |
| echoes that ended a reply, of 272 | 0 | 0 | 0 |

Parakeet writes these people's "stop" down less often than that of the tests' own.

With [less of what comes before](#what-comes-before-a-short-sound) Parakeet is surer, so a
stricter scale was tried again on the same people, with 0.4 s before the sound:

|  | 0.25 and 0.5 | 0.35 and 0.65 |
| --- | --- | --- |
| a reply that says it later on, at 1 s | 76 + 0 | 74 + 0 |
| at 2.5 s | 76 + 0 | 74 + 0 |
| one that starts with it, at 1 s | 13 + 42 | 13 + 35 |
| at 1.5 s | 19 + 40 | 19 + 34 |
| echoes that ended a reply, of 272 | 0 | 0 |

So it stays as it is: the stricter one only loses people.

### What comes before a short sound

A short sound over a reply is written down with about 1.3 s from before it. Parakeet knows
many languages, and the more there is before a clipped word, the more often it writes it down
in another one. So it gets no more than 0.4 s (`leads` in `internal/transcribecpp/lead.go`).
Whisper gets all of it, as before.

`TestSurenessOfAnOrder` chose that on 29 December 2026, on the 300 other people. How many of
their "stop"s were written down as an order and at least 0.25 sure:

| before the sound | -16 dB | -20 dB | -30 dB | "up", "off", "go", "down" and "left", of 1500 | echoes of other words, of 2867 |
| --- | --- | --- | --- | --- | --- |
| all | 180 | 141 | 124 | 0 | 0 |
| 0.7 s | 197 | 173 | 166 | 0 | 0 |
| 0.5 s | 218 | 204 | 216 | 0 | 0 |
| **0.4 s** | **227** | **213** | **224** | 0 | 0 |
| 0.3 s | 221 | 206 | 225 | 0 | 0 |
| 0.2 s | 224 | 205 | 226 | 0 | 0 |
| 0.1 s | 222 | 202 | 210 | 0 | 0 |
| none | 199 | 182 | 150 | 0 | 0 |

Written down as an order but less sure were "up", "left" and "down" once each, with 0.4 s,
0.5 s and none, and two echoes with 0.2 s.

The sound begins where the detector hears speech, which is after the hiss of "stop". Without
a lead that is cut off.

The tests' own 150 people, on the same day. How many ended the reply at the first try, or at
either for the one that starts with it:

|  | all of what came before | 0.4 s | target |
| --- | --- | --- | --- |
| a reply's own "stop", 1.5 s in | 105 | 122 | 120 |
| 2 s in | 113 | 134 | 120 |
| a reply that says it later on, 1 s in | 129 | 125, missed | 132 |
| 1.5 s in | 120 | 119, missed | 132 |
| 2 s in | 113 | 135 | 132 |
| 2.5 s in | 125 | 129, missed | 132 |
| one that starts with it, 1 s in | 57 | 97 | 38 |
| 1.5 s in | 80 | 99 | 38 |
| 2 s in | 108 | 127 | 38 |
| 2.5 s in | 103 | 127 | 38 |
| "stop" over a reply, -13 to -30 dB | 136 to 146 | 136 to 146 | 120 |
| the same, at -35 dB | 113 | 113 | |

Two echoes in patches were taken for "stop" over a reply that doesn't say it, of 1751
sounds, and none with all of the audio. The test allows 13, and turbo had 11. No other echo
was taken for one.

What an early "stop" still misses isn't silence. Of 200 of the other people's, said 1 to 2 s
into a recording, 18 to 24 were written down as something else, in no pattern: "sta" 3 to 5
times, "стоп" 1 to 4, "tab", "esto", "start". Another 5 to 9 were never noticed as a sound.
With all of the audio 23 to 28 were something else.

### Words with an unsounded r

An Australian doesn't sound the r in "Mars" or "market", but does in "very", and in
"far" before a vowel. [unsounded_r.txt](unsounded_r.txt) has those of the 335 sentences,
from Misaki's American dictionary and, for the names it lacks, by hand. They are 491 of
3405 words. They are longer than the rest, and long words are wrong more often, so the
rest are also given as if they were as long. Words wrong in quiet, on the same day:

|  | unsounded r | the rest | the rest, if as long | difference, 95% within |
| --- | --- | --- | --- | --- |
| `whisper-large-v3-turbo`, as shipped | 39, 7.9% | 6.0% | 7.7% | +0.3 points, -2.7 to +3.3 |
| `whisper-large-v3-q5` | 35, 7.1% | 5.3% | 6.8% | +0.4, -2.3 to +3.2 |
| TheWhisper turbo, q5 | 27, 5.5% | 4.9% | 6.5% | -1.0, -3.4 to +1.5 |
| TheWhisper turbo, q8 | 26, 5.3% | 4.8% | 6.5% | -1.2, -3.5 to +1.2 |
| Cohere Transcribe 2 | 22, 4.5% | 3.2% | 4.7% | -0.2, -2.2 to +2.1 |
| Cohere Transcribe 2 Nano | 29, 5.9% | 4.0% | 5.8% | +0.1, -2.2 to +2.5 |
| Qwen3-ASR 1.7B | 32, 6.5% | 3.6% | 4.7% | +1.8, -0.8 to +4.5 |
| Parakeet Ultra 0.6B | 27, 5.5% | 4.2% | 6.1% | -0.6, -2.8 to +2.0 |

**There are too few to tell.** No model gets them wrong more often beyond chance in
quiet, and a difference of up to about 3 points would not show. Without the names,
Whisper turbo has 5.5% of them wrong and 3.9% of the rest if as long, which is also
within chance. In noise it is the same, but that Qwen3-ASR and Parakeet Ultra have 3.5
and 2.8 points more wrong without the names, just beyond it: with so many comparisons,
one or two are expected to be.

Such mistakes do happen. Of the shipped model's 39, about seven are what the word sounds
like without its r: "soar" as "saw", "center" as "Santa", "nor" as "no", "carport" as
"carpet", "autoharp" as "hall of". Cohere's still has "soar", "nor" and "carport". A
name that is often misheard this way is best listed under *Names to listen for*.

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

Turn detection is asked again as a pause goes on, at 300, 370 and 440 ms, as
the silence can change its mind. On 24 December 2026, at the default `pause`:

| | asked once | asked again |
| --- | --- | --- |
| ends noticed after more than 500 ms, of 396 requests | 18 | 7 |
| the same, of 335 sentences read aloud | 30 | 16 |
| silence before an end is noticed, 95% within | 3.0 s | 328 ms |
| the requests and sentences split | 274 of 731 | 279 of 731 |
| pauses for thought kept | 28 of 30 | 26 of 30 |

Asking later still, at 0.8 or 1.2 s, ended one more turn of 210 and cut into more
pauses for thought. The turns it never finds the end of wait for `max_pause`.

### Requests that become several prompts

Each request is one recording of somebody asking an assistant for something.
It is split if a turn ends inside it: the agent then gets the first part alone,
and the rest as another prompt. On 24 December 2026:

| `pause` | several sentences, with a question | several, with none | one sentence | silence before the end is noticed, for half |
| --- | --- | --- | --- | --- |
| `200ms`, the default | 68 of 84 | 53 of 72 | 107 of 240 | 232 ms |
| `400ms` | 45 | 41 | 56 | 424 ms |
| `600ms` | 25 | 16 | 24 | 616 ms |
| `800ms` | 8 | 4 | 8 | 808 ms |
| `1s` | 4 | 3 | 8 | 1032 ms |

A longer `pause` delays every reply by as much. Slop-bot's Voice page
[joins](../../slop-bot/docs/web.md#going-on-after-a-pause) what is said before
any reply is heard instead, which delays none. Joining what is said within a
second of a turn's end leaves 2, 3 and 5 split at `200ms`.

The requests were sorted by their transcripts, so a few may be in the wrong
column, and people who record requests for a data set may pause more than in talk.

## Words that nobody said

A microphone that is always open hears a little of whatever is said near it,
and Whisper makes words of it. Hands-free, a transcript is doubted, so that the page
doesn't send it unasked, if it has:

- **hardly any speech** (`BRIEF`): up to 400 ms of it, or up to 704 ms in one
  word. "Yes", "no", "stop", "cancel" and the like pass from 250 ms, if the
  engine was at least 25% sure of them
- **only words that Whisper makes up** (`MADE_UP`): a stock phrase such as
  "Thank you", or only words from the vocabulary it was given. This goes for
  push-to-talk too

Of 60 scraps of each length, cut from sentences at -26, -40 and -50 dB, on
24 December 2026 with `listen-gpu`:

| length | sent | held back | no words |
| --- | --- | --- | --- |
| 150 ms | 0, 0, 0 | 31, 22, 15 | 29, 38, 45 |
| 300 ms | 1, 0, 0 | 46, 46, 38 | 13, 14, 22 |
| 500 ms | 30, 25, 19 | 26, 31, 34 | 4, 4, 7 |
| 700 ms | 45, 42, 41 | 11, 12, 11 | 4, 6, 8 |
| 1 s | 46, 48, 51 | 12, 11, 7 | 3, 2, 2 |

The hint for short orders, below, has Whisper make words of
more scraps: on 26 December 2026, 25 of the 180 of 300 ms gave none, and 49
without it. Nearly all of those were held back. 5 were sent, "okay", "right" and
"stop", and 1 without it.

From half a second, a scrap is often several words that somebody did say, and
only its loudness could tell whose. Silence, hiss and taps gave no words.

One word, by 150 people each. An utterance with at most 1.2 s of speech is
transcribed with a hint that it may be "Stop", "Cancel" or "Be quiet". On
26 December 2026, without the hint and with it:

| said | sent | held back | no words | sent as something else |
| --- | --- | --- | --- | --- |
| "yes" | 136, 139 | 12, 10 | 3, 2 | 1, 1: "yeah" |
| "no" | 132, 142 | 16, 7 | 3, 2 | 3, 1 |
| "stop" | 133, 142 | 14, 5 | 3, 3 | 0, 0 |
| "go" | 123, 133 | 23, 13 | 4, 4 | 0, 0 |
| "stop", others talking 12 dB below | 129, 147 | 23, 7 | 3, 1 | 22, 10 |
| "up", "down", "left" and "off", with the hint alone | 13 of 600 | 575 | 13 | 8, three of them "stop" |

A row can come to more than 150: a recording can become two turns. With others
talking, most of what was sent as something else had their words in it. "Start",
"stomp", "go" or "stock" came instead of "stop" 5 times without the hint, and
once with it.

On a phone "Stop" was also heard as "Start talking", which none of these
recordings gave. The Voice page holds that back by itself, as it does "Start".
Kokoro's "Cancel" and each longer command but one were sent for all 12 voices,
"Start the build" among them. "Start it" was often heard as "Started" and held
back, with the hint or without. "Dismiss that" was sent for all 12, and "Send that"
for 11: the other was held back as brief, which the page heeds all the same.

### "Dismiss all"

On a phone it was often heard as "dismissal". On 28 December 2026, 12 of Kokoro's
voices said it at 1.3 times their usual speed, and `whisper-large-v3-turbo` wrote it
down on a processor, with the hint for short orders. This is the transcriber alone,
not a test here:

| what the microphone gets | "dismiss all" | "dismissal" | something else |
| --- | --- | --- | --- |
| a phone's: narrow, with some noise | 11 | 1 | |
| the same, others talking | 10 | 2 | |
| noise 6 dB below | 9 | 2 | "Dismiss, Ola" |
| noise as loud | 5 | 2 | "Dismissable", "Dismissed", "It's my saw", "Give me soul", "This mess is old" |
| the start cut off | 11 | 1 | |

"Dismissed" was also heard for "dismiss", once of 2. "Dismiss that" was right for all 12
on the phone, and for 4 with noise as loud. None of its other eight was "dismiss all"
or "dismissal", but one was "Dismissed now". "This missile" was heard as "dismissal" both times.
"This is all", "Is that all", "Miss that", "The small one" and "Discuss all" were
heard as they were said.

Adding "Send that. Dismiss that. Dismiss all." to the hint did no good. Of 19 "dismiss
all", 9 were right and 8 were "Dismis all". The other 2 were what somebody in the
background said, which never happened without it. "Dismissal", when that was said,
became "dismiss all" for 2 of 4. So the hint stays as it is, and the Voice page
takes "dismissal" for "dismiss all".

### "Discard" and the words on the page's buttons

"Discard" is on the button of "Is this right?", and saying it did nothing. It is heard
well enough. But said alone it is one word, with less speech than one word needs to be
sure of (704 ms), and it isn't among the answers that pass from 250 ms, as "yes", "no" and
"cancel" are. So it came in doubt as brief, and the page took it for no answer. On 28
December 2026, 12 of Kokoro's voices said each once, at -20 dB with white noise that far
below it, and `whisper-large-v3-turbo` wrote it down with the hint for short orders:

| said | noise | written | speech | brief | unclear |
| --- | --- | --- | --- | --- | --- |
| "Discard" | none | 12, one as "Discarde" | 608 to 1088 ms | 2 | 11 |
| "Discard" | 12 dB below | 11, and "Disguard" | 544 to 960 ms | 6 | 7 |
| "Discard" | 6 dB below | 10, and "Discord" twice | 480 to 896 ms | 7 | 9 |
| "Discard" | as loud | 8, and "Discord" twice, "discount", "Disguise" | 512 to 896 ms | 9 | 8 |
| "Discard that" | none | 12 | 736 to 1312 ms | 0 | 11 |
| "Discard that" | as loud | 9, and "Discard", "Discard them", "The scar is out" | 480 to 1056 ms | 1 | 10 |
| "Discard all" | none | 11, and "Discard all the" | 704 to 1280 ms | 0 | 10 |
| "Discard all" | 6 dB below | 12 | 576 to 1056 ms | 0 | 3 |
| "Send" | none | 9, and "Zend" twice, "Sender" | 352 to 800 ms | 10 | 1 |
| "Send" | 6 dB below | 10, and "Sand", "Zand" | 352 to 672 ms | 12 | 6 |
| "Help" | none | 10, and "Helbert", "Help is..." | 416 to 704 ms | 11 | 0 |

"Keep", "Clear" and "Start" were brief for all 6 voices that said them, with 352 to 640 ms.
"Don't send" never was.

Only the page knows which words are on the buttons of what it asks, so it is the page that
takes those with 250 ms of speech or more, though brief, and nothing changes for the same
words with no question open. For what sends or agrees they also have to be clear, but for
[the button's own word](#an-unsure-send). "Discard"
is nearly always unclear, so for a no they needn't be. The page takes "Disguard",
"Discarde" and "Discard all the" for what they stand for. It asks again at "Discord", which
people do say.

### An unsure "send"

A lone "send" that was under 0.8 sure was no answer. Parakeet never is that sure of one, so
with it none ever counted. `TestAccuracyOfAnAnswer`, on 29 December 2026 on a Radeon RX 9070
XT, had 14 of Kokoro's voices say "Send" in quiet and with somebody else 12 and 6 dB below,
14 others to judge by, "send" cut out of people's sentences, and what isn't "send": "sent",
"sense", "self", "spend", "ten" and so on, cut out in the same way, and scraps. Written down
as "send", and at least so sure:

| to choose by | any | 0.1 | 0.2 | 0.25 | 0.3 | 0.5 | 0.8 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| answers, of 168: Parakeet | 68 | 68 | 67 | **64** | 62 | 50 | 0 |
| cut out of a sentence, of 298 | 46 | 41 | 23 | 20 | 15 | 5 | 0 |
| not "send", of 937 | 5 | 4 | 2 | **1** | 1 | 0 | 0 |
| answers, of 145: turbo | 84 | 84 | 84 | | 84 | 81 | **63** |
| cut out of a sentence, of 298 | 146 | 146 | 142 | | 129 | 100 | 56 |
| not "send", of 855 | 49 | 48 | 45 | | 41 | 31 | **12** |

| to judge by | any | 0.1 | 0.2 | 0.25 | 0.3 | 0.5 | 0.8 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| answers, of 168: Parakeet | 73 | 73 | 69 | **69** | 68 | 62 | 0 |
| cut out of a sentence, of 286 | 38 | 26 | 14 | 12 | 12 | 3 | 0 |
| not "send", of 1173 | 3 | 1 | 0 | **0** | 0 | 0 | 0 |
| answers, of 146: turbo | 102 | 102 | 102 | | 101 | 95 | **75** |
| cut out of a sentence, of 286 | 136 | 135 | 126 | | 118 | 98 | 50 |
| not "send", of 1015 | 47 | 46 | 39 | | 32 | 20 | **14** |

Turbo's are of fewer recordings, as some timed out: the test had it hear many at once then,
and now has one after another. It hasn't run again since.

So Parakeet's 0.25 is enough, which is 0.6 on its scale (`sureAnswer` in `internal/doubt`).
Turbo keeps to 0.8: it takes other words for "send" as it is, more with less, and what is
sent can't be taken back. Those numbers are for a word that the page waits for: only it knows
whether "send" is on the button.

**It still works less than half of the time with Parakeet:** 69 of 168, as it writes down only
73 as "send". The rest are "sender", "sand", "sando", "ascend" and the like, and now and then
another language's "sen då". With turbo 75 of 146 count. These are a synthesiser's voices, some
of which do add a vowel at the end, and people may fare better.

Less silence before the word [helps with "stop"](#what-comes-before-a-short-sound), but hardly
here. The 28 voices said "Send" at four speeds, straight to Parakeet with 0.5 s of silence
after it. Written down as "send", of 112:

| silence before | 1 s | 0.6 s | 0.4 s | 0.2 s | 0.1 s | none |
| --- | --- | --- | --- | --- | --- | --- |
|  | 32 | 33 | 37 | 39 | 38 | 52 |

Only with none is it more, and still less than half. An utterance's start isn't known well
enough to cut it there: "stop" is heard less often that way. So Parakeet gets what comes before
an utterance as before.

### An unsure "yes"

A lone "yes" had to be 0.8 sure too. `TestAccuracyOfAYes` has people say it alone and in the
middle of a sentence, and "yet", "yellow", "yesterday", "yeah", "send", "no", "stop" and the like.
On 29 December 2026, written down as "yes", and at least so sure:

| to choose by | any | 0.1 | 0.25 | 0.5 | 0.8 |
| --- | --- | --- | --- | --- | --- |
| said alone, by 300 other people: Parakeet | 273 | 273 | **272** | 268 | 150 |
| cut out of a sentence, of 150 | 139 | 139 | 139 | 133 | 61 |
| not "yes", of 660 | 1 | 1 | **0** | 0 | 0 |
| said alone: turbo | 277 | 277 | 275 | 269 | **98** |
| cut out of a sentence | 145 | 145 | 145 | 142 | 51 |
| not "yes" | 3 | 3 | 3 | 3 | **1** |

| to judge by | any | 0.1 | 0.25 | 0.5 | 0.8 |
| --- | --- | --- | --- | --- | --- |
| said alone, by 150 people: Parakeet | 138 | 138 | **137** | 134 | 70 |
| cut out of a sentence, of 300 | 273 | 273 | 267 | 252 | 78 |
| not "yes", of 2287 | 4 | 4 | **3** | 2 | 0 |
| said alone: turbo | 142 | 141 | 139 | 136 | **54** |
| cut out of a sentence | 287 | 287 | 285 | 278 | 93 |
| not "yes" | 5 | 5 | 5 | 2 | **0** |

So with 0.8 about half of the answers were refused. The 0.25 that is enough for "send" is
enough for "yes" too, and nine in ten count. All that was taken for it then was "yet", 3 times
of 80. The page does this for "yes" alone, not for "yeah" or "yes please".

Turbo is 0.8 sure even less often, a third of the time. It has no scale of its own, so
that stays as it was.

### "Cancel" and "second"

Hands-free, "cancel" ends the agent's turn, and the page asks first if it may have
been misheard. Whether that is every time depends on how often it is in doubt. On
28 December 2026 Kokoro's voices said it and the places in a list, once each at their
usual speed and clean, and `whisper-large-v3-turbo` wrote them down on a processor.
Not every voice said every word:

| said | voices | written | speech | in doubt |
| --- | --- | --- | --- | --- |
| "cancel" | 6 | all right | 512 to 640 ms | 0 |
| "cancel", with hiss 10 dB below | 6 | all right | 480 to 576 ms | 0 |
| "cancel that" | 6 | all right | 640 to 960 ms | 0 |
| "second" | 12 | 11 right, "Seconder" | 480 to 864 ms | 10, brief |
| "third" | 7 | 6 right, "Zarg" | 384 to 608 ms | 7, brief |
| "first" | 5 | all right | 480 to 640 ms | 5, brief |
| "last" | 5 | 4 right, "Lost" | 576 to 736 ms | 4, brief |
| "two" | 4 | "2" twice, "Two" twice | 320 to 608 ms | 4, brief |
| "three" | 3 | "3" once, "Three" twice | 416 to 576 ms | 3, brief |
| "one" | 2 | "One", "Want" | 448 and 512 ms | 2, brief |
| "number two" | 4 | "Number 2" | 736 to 1024 ms | 4, as a number |

- **"Cancel" is hardly ever brief.** It is one of the words that pass from 250 ms, and
  the engine was 87% to 94% sure of it. So the page can ask whenever there is any
  doubt, and mostly doesn't have to. "Candle" and "cancelled", 4 voices each, were
  never written as "cancel".
- **A place alone nearly always is.** So being brief can't keep it from answering
  "Which chat?". Nothing is lost if it is wrong, as the page says where it went.
- Neither "seconds" nor "to" or "too" was ever written, so the page doesn't take them
  for a place: it asks again.

These are clear voices. How often somebody's "cancel" is in doubt on a phone, in a
room, wasn't measured.

### Scraps that nobody needs to see

How much speech there was in what was heard, on 27 December 2026. The scraps are
from only 84 of the sentences, as the rest weren't there yet:

| with at most | 192 ms | 256 ms | 288 ms |
| --- | --- | --- | --- |
| scraps of 150 ms, of 114 | 105 | 114 | 114 |
| scraps of 300 ms, of 167 | 28 | 74 | 136 |
| "yes", "no", "stop" and "go", of 591 | 16 | 32 | 38 |
| "down", "left" and "off", of 446 | 15 | 31 | 51 |
| "up", of 143 | 10 | 46 | 83 |

No length tells them apart. A phone's log, nearly all of it somebody trying the
page, had 11 that were held back as brief with 96 to 224 ms of speech at -14 to
-18 dB, as loud as whoever holds it. What was held back as made up was mostly
quieter, down to -40 dB. So the Voice page puts a scrap out of sight only if it
has at most 256 ms of speech and is also 6 dB quieter than the user usually is.
In that log, for a user at -15 dB, that is 10 of 36. How often a user says a
word so short and so quietly wasn't measured.

### Parts of a request

No sentence that was one turn was held back. Of those that a pause split,
5% of the parts were, so the page should join a part to its request before it
heeds a `BRIEF`.

### Someone further away

Hands-free, the page holds back what is 10 dB quieter than the user usually is,
or 8 dB on *Low*. It takes the first voice there is for the user's. Of
the utterances of 14 conversations, once in turns and once with the
other voice all through, on 24 December 2026:

| the other is quieter by | held on *Normal*: theirs | the user's | held on *Low*: theirs | the user's |
| --- | --- | --- | --- | --- |
| 10 dB | 124 of 281 | 11 of 217 | 199 | 13 |
| 15 dB | 287 of 295 | 13 of 216 | 295 | 18 |
| 20 dB | 304 of 304 | 13 of 211 | 304 | 22 |
| 25 dB | 322 of 322 | 12 of 214 | 322 | 26 |

The user's are sent with a tap. 6 dB on *Low* held back about a fifth of them.
These are recordings mixed at set levels: no phone was tried, and one that
evens out loudness by itself would bring the two closer.

## Talking over a reply

What was taken for the user while a reply played, of 30 recordings each, and
how long it took from the start of the recording, for half of them. On 24 December 2026:

| | `low` | `normal` | `high` |
| --- | --- | --- | --- |
| a voice, close (-20 dB) | 30, 460 ms | 30, 260 ms | 30, 160 ms |
| a voice, as usual (-26 dB) | 30, 580 ms | 30, 300 ms | 30, 160 ms |
| a voice, far (-34 dB) | 17, 780 ms | 30, 480 ms | 30, 160 ms |
| what is left of the reply, -35 dB | 11 | 29 | 30 |
| what is left of the reply, -42 dB | 0 | 11 | 30 |
| what is left of the reply, -50 dB | 0 | 0 | 22 |
| what is left of the reply, -58 dB | 0 | 0 | 0 |
| four others talking, -35 dB | 25 | 30 | 30 |
| four others talking, -45 dB | 0 | 0 | 30 |
| a fan or a road, -30 dB | 0 | 0 | 0 |
| typing, -30 dB | 0 | 0 | 0 |

`off` let nothing through. Noise is no trouble: it isn't speech. Speech that
isn't the user's is, and only its loudness tells it apart. So what matters is how
much of a reply a phone's echo cancellation leaves, which `e2e/phone.sh` shows.
The levels here are averages over a recording, and its loudest words are louder.

### "Stop" over a reply

150 people said "stop" while a reply's echo went on, at normal sensitivity. On 26
December 2026, how many ended it by talking for long enough, and how many now that
a shorter sound is transcribed too:

| loudness of the "stop" | echo | long enough | now |
| --- | --- | --- | --- |
| -16 dB | -70 dB, as good as none | 133 | 148 |
| -20 dB | -70 dB | 122 | 148 |
| -20 dB | -50 dB | 126 | 144 |
| -26 dB | -50 dB | 103 | 144 |
| -30 dB | -50 dB | 77 | 145 |
| -35 dB | -50 dB | 39 | 138 |
| -13 dB, 3 s into a reply that says "stop" too | -70 dB | 141 | 146 |
| -16 dB, 3 s into a reply that says "stop" too | -70 dB | 138 | 147 |

Then Kokoro's eight voices read replies with nobody talking: nine short ones, 339 s
in all, three of which say "stop" or "top" and three "start", "step" or "status",
and two long ones, 344 s in all, one of which is about stopping a server:

| what is left of the echo | transcribed | taken for "stop" | long enough to end it anyway |
| --- | --- | --- | --- |
| short replies, all through, -48 dB | 2 | 0 | 0 of 72 |
| short replies, all through, -42 dB | 265 | 1 | 15 |
| short replies, in patches of 120 to 190 ms, -30 dB | 280 | 3 | 1 |
| short replies, in patches of 120 to 190 ms, -26 dB | 322 | 2 | 2 |
| short replies, in patches of 120 to 190 ms, -20 dB | 342 | 3 | 2 |
| long replies, all through, -70 dB | 0 | 0 | 0 of 16 |
| long replies, all through, -42 dB | 163 | 2 | 13 |
| long replies, in patches of 120 to 190 ms, -30 dB | 180 | 0 | 0 |
| long replies, in patches of 120 to 190 ms, -20 dB | 197 | 0 | 1 |

The reply about stopping a server never ended itself by a short sound: its own words
rule that out. That also refused somebody's own "stop", for as long as the reply went
on: a phone's log had four, 0.80 to 0.99 sure and -14 to -17 dB. So one that is 0.6
sure and at -20 dB or louder counts all the same, once the reply has gone on for 3 s
with no loud speech or noise over it. Without those 3 s, three of 88 replies in patches
at -20 dB ended themselves in their first words. With them none did, in four different
sets of patches, though 50 patches there were loud and sure enough. An echo that is
hardly there, at -70 dB, does sound like speech to the detector, so only what is above
the sensitivity's level counts against the 3 s. Trusting any "stop" that isn't among the words read around that moment was no better: how far a reply has got is known in samples, and one full of
numbers is read at 5 to 6 letters a second, others at 12 to 19.

People say "stop" sooner than after 3 s, and a phone's log had three that were refused
about 2 s into a reply, 0.98 to 1.00 sure, and ten repeats after them. So one also counts
while the reply can't have read out such a word yet, and when it is said more often than
the reply can have read it. The same 150 people at -16 dB, over a reply at -70 dB, and
again 1.5 to 2 s later, all judged by their words. A larger run than
`TestAccuracyOfAnEarlyStop`, which keeps the first and third reply and echoes at -21 dB
for good. How many ended the reply at the first
try, and how many more at the second, on 27 December 2026:

| the reply | "stop" at | before | now |
| --- | --- | --- | --- |
| says it after 143 letters | 1 s | 28 + 1 | 141 + 0 |
| | 1.5 s | 19 + 1 | 140 + 1 |
| | 2 s | 34 + 3 | 142 + 1 |
| | 2.5 s | 130 + 0 | 144 + 0 |
| says it after 46 letters | 1 s | 10 + 4 | 98 + 13 |
| | 1.5 s | 18 + 0 | 18 + 41 |
| | 2 s | 27 + 4 | 27 + 37 |
| | 2.5 s | 123 + 0 | 123 + 0 |
| starts with it (75 people) | 1 s | 3 + 2 | 3 + 29 |
| | 1.5 s | 6 + 1 | 6 + 18 |
| | 2 s | 13 + 1 | 13 + 22 |
| | 2.5 s | 63 + 0 | 63 + 1 |
| never says it (75 people) | 1 to 2.5 s | 73 to 75 | the same |

So a reply that has read out such a word in its first 3 s is hard to stop just then,
unless it is known when it was played ([below](#a-reply-that-says-stop-itself)).

A reply that says "stop" twice gives two echoes, so 1,008 replies said it two or three
times, 1 to 10 s apart, in four voices, at -21, -18 and -15 dB:

| what came back | ended before | now |
| --- | --- | --- |
| patches of all of it, 504 replies | 0 | 1 |
| nothing but each "stop", 504 replies | 154 | 154 |

The one was at -15 dB: other words, heard as "stop" 0.70 sure before the reply came to
its own. Asking for 0.75 there would have refused it, and up to 7 of the 150 at the first
try in the first reply, 15 in the second. The 154 are by the rule of 3 s of quiet: an echo
that leaves out all but one word is made up, and that word alone sounds like somebody at
the microphone. Counting repeats ended 50 of the first 504 before it asked for quiet and
0.9 sure, and none since. The loudest sound in a phone's log that may be an echo was -21 dB.

#### A reply that says "stop" itself

Kokoro works out how long each sound is, and with what the page says it has played that
tells when a word was. So only a "stop" from 0.3 s before the reply's own to 1 s after it
is doubted, and one that comes within 1.1 s of one that was refused. 75 of the people
above, first try + second try, on 27 December 2026:

| the reply | "stop" at | guessed | known |
| --- | --- | --- | --- |
| starts with it | on the word | 6 + 1 | 3 + 66 |
| | 1 s | 3 + 30 | 15 + 52 |
| | 1.5 s | 6 + 19 | 64 + 4 |
| | 2 s | 13 + 21 | 64 + 3 |
| | 2.5 s | 63 + 1 | 61 + 6 |
| starts with it, and says it twice more | on the word | 1 + 1 | 0 + 68 |
| | 1 s | 4 + 12 | 10 + 57 |
| | 1.5 s | 6 + 2 | 54 + 3 |
| | 2 s | 6 + 2 | 61 + 4 |
| | 2.5 s | 63 + 0 | 70 + 0 |
| says it at 2.3 s | on the word | 25 + 13 | 18 + 48 |
| | 1 s | 43 + 9 | 53 + 4 |
| | 1.5 s | 9 + 16 | 7 + 37 |
| | 2 s | 15 + 15 | 10 + 59 |
| | 2.5 s | 62 + 1 | 56 + 11 |

A phone sounds speech later than the page thinks, a Bluetooth speaker much later. Three
replies that say it three or four times, in eight voices, came back that late in patches at
-21 dB, cut in six ways: 144 replies for each. How many ended themselves:

| late by | 0 s | 0.3 s | 0.6 s | 1 s | all |
| --- | --- | --- | --- | --- | --- |
| guessed | 2 | 1 | 2 | 1 | 6 of 576, 1% |
| known | 3 | 4 | 3 | 8 | 18 of 576, 3% |
| the same without the word | 15 | | | 10 | 25 of 288, 9% |

What ends them is a scrap of another word that is heard as "stop", often as surely as a
person's, so neither the time nor asking for more sureness keeps it out. A reply without
the word has none of these conditions, and ends itself more often. That is a rough
comparison: it goes by the sentence (0, 11 and 14 of 96), and "pause" or "close", said
instead, may sound like it too. In three checks no reply was cut off on a phone, so this
echo is harsher than that one's.

`TestAccuracyOfAReplysOwnStop` hears the 576 again, and allows what chance does over the
measured rate: 30 of all, 16 of those 1 s late.

Five other replies that say it two to four times came back in the same voices, 40 for
each. How many ended themselves that don't when it is guessed:

| | late by | 0 s | 0.3 s | 0.6 s | 0.8 s | 1 s |
| --- | --- | --- | --- | --- | --- | --- |
| -21 dB | patches, or "stop"s alone | 0 | 0 | 0 | 0 | 0 |
| -16 dB | patches | 0 | 1 | 2 | 0 | 1 |
| -16 dB | "stop"s alone | 0 | 0 | 0 | 0 | 0 |

With 0.5 s after the word instead of 1 s, 66 of the 75 at 1 s end the first reply at
once, but 13 more of 40 replies end themselves when 0.8 s late. Without the 1.1 s, 2 of
288 in patches did when up to 0.6 s late, in another set of replies: the scrap after an
echo of "stop" is heard as another.

No voice reads faster than 22 letters a second over the first words of a reply, spaces
included, so what can have been read by a moment is taken at 25.

A phone was tried once, on 26 December 2026: three replies of 20 to
31 s, and one about stopping a server, left no sound that was logged, so -70 dB is
most like it. Echo as loud as -42 dB or in patches is made up.

A short "stop" has to be 0.25 sure, or 0.6 for 10 s after another sound as loud. With
0.6 always, 282 of 303 short ones over hardly any echo were taken, and 298 now; over
an echo at -50 dB, 218 of 272, and 244 now. With 0.25 always it is no more than that,
and 7 of 262 patches passed for one instead of 3. Counting quieter sounds as an echo
too spared one false stop in 265 at -42 dB, and lost 9 of the 150 at -35 dB.

From the end of the word to hearing it took 284 ms, 95% within 316 ms, on a
graphics card with nothing else to do, and 380 to 410 ms with a phone. 120 ms of that
is waiting for quiet and the rest is writing it down, so the most that the limit of
one every two seconds can use of the card is about 8%. Without the hint of "Stop", 90
of the 150 at -30 dB ended the reply, not 140.

## How far to trust it

Fillers and corrections come from a synthetic voice, and the Australians read
from a page: we found no open recordings of Australians who talk freely. So
the scores say less about real talk than about reading.

`phrases` needs a recording of each line, a 16-bit mono WAV at any sample
rate, in `/tmp/clips/phrases/<voice>/<line>.wav`. Without them it is skipped.

The recordings are Common Voice 17 (Mozilla, CC0), Smart Turn's test data
(Daily, CC BY 4.0) and Speech Commands 0.02 (Google, CC BY 4.0).
