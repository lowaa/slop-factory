# What the Voice page is doing

Made from the chart itself (`slop-bot/web-console/src/voice/chart/`) by
`npx vitest run src/voice/chart/desk_chart.test.ts -u` in `slop-bot/web-console`.
Don't edit it: that test fails when it is stale.

The regions go on side by side, and an event is for all that have anything to do
with it. A state's moves are tried in order, and the first whose condition holds
is taken. "Does" is what the page then carries out, in that order. What isn't
here yet is in `voice_desk.ts`.

## link

```mermaid
stateDiagram-v2
  state "any state" as any
  [*] --> closed
  closed --> dialling: PRESS, REDIAL
  any --> dialling: HANDS_FREE_ON
  any --> closed: LEAVE
  dialling --> dialling: HANDS_FREE_OFF [the page stays]
  dialling --> closed: HANDS_FREE_OFF [otherwise]
  dialling --> lost: LINK_LOST
  dialling --> connected: LINK_OPENED [all is back, and the user isn’t talking], LINK_OPENED [otherwise]
  connected --> dialling: HANDS_FREE_OFF [the page stays]
  connected --> closed: HANDS_FREE_OFF [otherwise]
  connected --> lost: LINK_LOST
  lost --> dialling: PRESS, REDIAL
```

| In | At | If | Goes to | Does |
|---|---|---|---|---|
| closed | PRESS |  | dialling | call |
| closed | HANDS_FREE_ON |  | dialling | hang_up, call |
| closed | REDIAL |  | dialling | call |
| closed | LEAVE |  | closed | hang_up, let_go_of_speaker |
| dialling | PRESS |  |  |  |
| dialling | HANDS_FREE_ON |  | dialling | hang_up, call |
| dialling | HANDS_FREE_OFF | the page stays | dialling | hang_up, call |
| dialling | HANDS_FREE_OFF | otherwise | closed | hang_up |
| dialling | LINK_LOST |  | lost | mourn_call |
| dialling | LEAVE |  | closed | hang_up, let_go_of_speaker |
| dialling | LINK_OPENED | all is back, and the user isn’t talking | connected | use_call |
| dialling | LINK_OPENED | otherwise | connected | use_call |
| connected | PRESS |  |  |  |
| connected | HANDS_FREE_ON |  | dialling | hang_up, call |
| connected | HANDS_FREE_OFF | the page stays | dialling | hang_up, call |
| connected | HANDS_FREE_OFF | otherwise | closed | hang_up |
| connected | LINK_LOST |  | lost | mourn_call |
| connected | LEAVE |  | closed | hang_up, let_go_of_speaker |
| lost | PRESS |  | dialling | call |
| lost | HANDS_FREE_ON |  | dialling | hang_up, call |
| lost | REDIAL |  | dialling | call |
| lost | LEAVE |  | closed | hang_up, let_go_of_speaker |

Ignored on purpose:

- closed: HANDS_FREE_OFF, LINK_OPENED, LINK_LOST
- dialling: REDIAL
- connected: REDIAL, LINK_OPENED
- lost: HANDS_FREE_OFF, LINK_OPENED, LINK_LOST

## chat

```mermaid
stateDiagram-v2
  state "any state" as any
  [*] --> none
  any --> opening: SELECT [a chat]
  any --> none: SELECT [otherwise], LEAVE
  opening --> joining: CHAT_OPENED [the last attempt]
  opening --> missing: CHAT_REFUSED [the last attempt]
  opening --> unreachable: CHAT_UNREACHABLE [the last attempt]
  unreachable --> joining: CHAT_OPENED [the last attempt]
  unreachable --> missing: CHAT_REFUSED [the last attempt]
  unreachable --> unreachable: CHAT_UNREACHABLE [the last attempt]
  unreachable --> opening: RETRY
  missing --> opening: RETRY
  joining --> live: FOLLOWING [live]
  joining --> gone: FOLLOWING [unavailable]
  joining --> shaky: FOLLOWING [otherwise]
  live --> live: FOLLOWING [live]
  live --> gone: FOLLOWING [unavailable]
  live --> shaky: FOLLOWING [otherwise]
  shaky --> live: FOLLOWING [live]
  shaky --> gone: FOLLOWING [unavailable]
  shaky --> cut_off: CUT_OFF_DUE
  cut_off --> live: FOLLOWING [live]
  cut_off --> gone: FOLLOWING [unavailable]
  gone --> live: FOLLOWING [live]
  gone --> gone: FOLLOWING [unavailable]
  gone --> shaky: FOLLOWING [otherwise]
```

| In | At | If | Goes to | Does |
|---|---|---|---|---|
| none | SELECT | a chat | opening | turn_to, open_chat |
| none | SELECT | otherwise |  |  |
| opening | SELECT | the same chat |  |  |
| opening | SELECT | a chat | opening | turn_to, open_chat |
| opening | SELECT | otherwise | none | turn_to |
| opening | LEAVE |  | none | turn_to |
| opening | CHAT_OPENED | the last attempt | joining | show_chat |
| opening | CHAT_OPENED | otherwise |  |  |
| opening | CHAT_REFUSED | the last attempt | missing |  |
| opening | CHAT_REFUSED | otherwise |  |  |
| opening | CHAT_UNREACHABLE | the last attempt | unreachable | start_timer reopening |
| opening | CHAT_UNREACHABLE | otherwise |  |  |
| unreachable | SELECT | the same chat |  |  |
| unreachable | SELECT | a chat | opening | stop_timer reopening, turn_to, open_chat |
| unreachable | SELECT | otherwise | none | stop_timer reopening, turn_to |
| unreachable | LEAVE |  | none | stop_timer reopening, turn_to |
| unreachable | CHAT_OPENED | the last attempt | joining | show_chat |
| unreachable | CHAT_OPENED | otherwise |  |  |
| unreachable | CHAT_REFUSED | the last attempt | missing |  |
| unreachable | CHAT_REFUSED | otherwise |  |  |
| unreachable | CHAT_UNREACHABLE | the last attempt | unreachable | start_timer reopening |
| unreachable | CHAT_UNREACHABLE | otherwise |  |  |
| unreachable | RETRY |  | opening | stop_timer reopening, open_chat |
| unreachable | RETURNED |  |  | stop_timer reopening, open_chat |
| unreachable | REOPEN_DUE | in sight |  | stop_timer reopening, open_chat |
| unreachable | REOPEN_DUE | otherwise |  |  |
| missing | SELECT | the same chat |  |  |
| missing | SELECT | a chat | opening | turn_to, open_chat |
| missing | SELECT | otherwise | none | turn_to |
| missing | LEAVE |  | none | turn_to |
| missing | RETRY |  | opening | stop_timer reopening, open_chat |
| joining | SELECT | the same chat |  |  |
| joining | SELECT | a chat | opening | stop_following, turn_to, open_chat |
| joining | SELECT | otherwise | none | stop_following, turn_to |
| joining | LEAVE |  | none | stop_following, turn_to |
| joining | FOLLOWING | live | live |  |
| joining | FOLLOWING | unavailable | gone |  |
| joining | FOLLOWING | otherwise | shaky | start_timer cut_off |
| live | SELECT | the same chat |  |  |
| live | SELECT | a chat | opening | stop_following, turn_to, open_chat |
| live | SELECT | otherwise | none | stop_following, turn_to |
| live | LEAVE |  | none | stop_following, turn_to |
| live | FOLLOWING | live | live |  |
| live | FOLLOWING | unavailable | gone |  |
| live | FOLLOWING | otherwise | shaky | start_timer cut_off |
| shaky | SELECT | the same chat |  |  |
| shaky | SELECT | a chat | opening | stop_following, stop_timer cut_off, turn_to, open_chat |
| shaky | SELECT | otherwise | none | stop_following, stop_timer cut_off, turn_to |
| shaky | LEAVE |  | none | stop_following, stop_timer cut_off, turn_to |
| shaky | FOLLOWING | live | live | stop_timer cut_off |
| shaky | FOLLOWING | unavailable | gone | stop_timer cut_off |
| shaky | FOLLOWING | otherwise |  |  |
| shaky | CUT_OFF_DUE |  | cut_off | stop_listening |
| cut_off | SELECT | the same chat |  |  |
| cut_off | SELECT | a chat | opening | stop_following, turn_to, open_chat |
| cut_off | SELECT | otherwise | none | stop_following, turn_to |
| cut_off | LEAVE |  | none | stop_following, turn_to |
| cut_off | FOLLOWING | live | live |  |
| cut_off | FOLLOWING | unavailable | gone |  |
| cut_off | FOLLOWING | otherwise |  |  |
| gone | SELECT | the same chat |  |  |
| gone | SELECT | a chat | opening | stop_following, turn_to, open_chat |
| gone | SELECT | otherwise | none | stop_following, turn_to |
| gone | LEAVE |  | none | stop_following, turn_to |
| gone | FOLLOWING | live | live |  |
| gone | FOLLOWING | unavailable | gone |  |
| gone | FOLLOWING | otherwise | shaky | start_timer cut_off |

Ignored on purpose:

- none: LEAVE, RETRY, RETURNED, REOPEN_DUE, CHAT_OPENED, CHAT_REFUSED, CHAT_UNREACHABLE, FOLLOWING, CUT_OFF_DUE
- opening: RETRY, RETURNED, REOPEN_DUE, FOLLOWING, CUT_OFF_DUE
- unreachable: FOLLOWING, CUT_OFF_DUE
- missing: RETURNED, REOPEN_DUE, CHAT_OPENED, CHAT_REFUSED, CHAT_UNREACHABLE, FOLLOWING, CUT_OFF_DUE
- joining: RETRY, RETURNED, REOPEN_DUE, CHAT_OPENED, CHAT_REFUSED, CHAT_UNREACHABLE, CUT_OFF_DUE
- live: RETRY, RETURNED, REOPEN_DUE, CHAT_OPENED, CHAT_REFUSED, CHAT_UNREACHABLE, CUT_OFF_DUE
- shaky: RETRY, RETURNED, REOPEN_DUE, CHAT_OPENED, CHAT_REFUSED, CHAT_UNREACHABLE
- cut_off: RETRY, RETURNED, REOPEN_DUE, CHAT_OPENED, CHAT_REFUSED, CHAT_UNREACHABLE, CUT_OFF_DUE
- gone: RETRY, RETURNED, REOPEN_DUE, CHAT_OPENED, CHAT_REFUSED, CHAT_UNREACHABLE, CUT_OFF_DUE

## command

```mermaid
stateDiagram-v2
  state "any state" as any
  [*] --> idle
  any --> asking: RUN [in doubt], ASK
  any --> seeking: RUN [otherwise], MAKE_CHAT
  any --> idle: GO_TO, TURNED
  seeking --> idle: FOUND [the last search]
  asking --> seeking: ANSWER [yes, look for it], YES [something to look for]
  asking --> idle: ANSWER [yes, send it], ANSWER [no], ANSWER [no to all], ANSWER [for the agent], ANSWER [a chat], YES [something to send], NO [the open question], AS_MESSAGE [the open question], PICK [the open question], HELD_GONE [asked about it]
```

| In | At | If | Goes to | Does |
|---|---|---|---|---|
| idle | RUN | in doubt | asking | look |
| idle | RUN | otherwise | seeking | look, seek |
| idle | MAKE_CHAT |  | seeking | look, seek |
| idle | ASK |  | asking | look |
| idle | GO_TO |  | idle | look, go |
| idle | TURNED |  | idle | look |
| seeking | RUN | in doubt | asking | look |
| seeking | RUN | otherwise | seeking | look, seek |
| seeking | MAKE_CHAT |  | seeking | look, seek |
| seeking | ASK |  | asking | look |
| seeking | GO_TO |  | idle | look, go |
| seeking | TURNED |  | idle | look |
| seeking | FOUND | the last search | idle | look, tell |
| seeking | FOUND | otherwise |  |  |
| asking | RUN | in doubt | asking | look |
| asking | RUN | otherwise | seeking | look, seek, stopped_choosing |
| asking | MAKE_CHAT |  | seeking | look, seek, stopped_choosing |
| asking | ASK |  | asking | look |
| asking | GO_TO |  | idle | look, go, stopped_choosing |
| asking | TURNED |  | idle | look, stopped_choosing |
| asking | ANSWER | yes, look for it | seeking | look, seek, answered |
| asking | ANSWER | yes, send it | idle | look, send_held, answered |
| asking | ANSWER | no | idle | look, answered, stopped_choosing, dismiss_held |
| asking | ANSWER | no to all | idle | look, dismiss_held, answered |
| asking | ANSWER | for the agent | idle | look, send_words, answered, stopped_choosing |
| asking | ANSWER | a chat | idle | stopped_choosing, look, go, answered |
| asking | ANSWER | another number |  | look, answered |
| asking | ANSWER | otherwise |  |  |
| asking | YES | something to look for | seeking | look, seek |
| asking | YES | something to send | idle | look, send_held |
| asking | YES | otherwise |  |  |
| asking | NO | the open question | idle | look, stopped_choosing, dismiss_held |
| asking | NO | otherwise |  |  |
| asking | AS_MESSAGE | the open question | idle | look, send_words, stopped_choosing |
| asking | AS_MESSAGE | otherwise |  |  |
| asking | PICK | the open question | idle | look, go, stopped_choosing |
| asking | PICK | otherwise |  |  |
| asking | HELD_GONE | asked about it | idle | look |
| asking | HELD_GONE | otherwise |  |  |
| asking | HUSH |  |  | look |

Ignored on purpose:

- idle: YES, NO, AS_MESSAGE, PICK, HELD_GONE, HUSH, ANSWER, FOUND
- seeking: YES, NO, AS_MESSAGE, PICK, HELD_GONE, HUSH, ANSWER
- asking: FOUND

## question

```mermaid
stateDiagram-v2
  state "any state" as any
  [*] --> none
  any --> on_screen: ASKING [a question, but no chat yet], ASKING [something else], ASKING [the same, on screen alone]
  any --> none: ASKING [no chat yet], ASKING [nothing]
  any --> wording: ASKING [something else, aloud]
  none --> on_screen: ASKING [otherwise]
  on_screen --> open: WORDED [not to be read out]
  on_screen --> being_read: WORDED [otherwise], ANSWER [not understood, the first time or of several chats]
  wording --> open: WORDED [not to be read out]
  wording --> being_read: WORDED [otherwise], ANSWER [not understood, the first time or of several chats]
  being_read --> open: WORDED [not to be read out], NOT_SAID [otherwise], HEARD_OUT [otherwise]
  being_read --> being_read: WORDED [otherwise], ANSWER [not understood, the first time or of several chats]
  being_read --> dying_away: HEARD_OUT [it still sounds]
  dying_away --> open: WORDED [not to be read out], FADED
  dying_away --> being_read: WORDED [otherwise], ANSWER [not understood, the first time or of several chats]
  open --> open: WORDED [not to be read out]
  open --> being_read: WORDED [otherwise], ANSWER [not understood, the first time or of several chats]
```

| In | At | If | Goes to | Does |
|---|---|---|---|---|
| none | ASKING | a question, but no chat yet | on_screen |  |
| none | ASKING | no chat yet | none |  |
| none | ASKING | nothing | none |  |
| none | ASKING | something else, aloud | wording | put_question |
| none | ASKING | something else | on_screen | put_question |
| none | ASKING | the same, on screen alone | on_screen |  |
| none | ASKING | otherwise | on_screen |  |
| none | ANSWER |  |  | notice |
| none | WORDED | no longer asked |  |  |
| none | WORDED | not to be read out |  |  |
| none | WORDED | otherwise |  | read_question, tune |
| on_screen | ASKING | a question, but no chat yet | on_screen |  |
| on_screen | ASKING | no chat yet | none |  |
| on_screen | ASKING | nothing | none |  |
| on_screen | ASKING | something else, aloud | wording | put_question |
| on_screen | ASKING | something else | on_screen | put_question |
| on_screen | ASKING | the same, on screen alone | on_screen |  |
| on_screen | ASKING | otherwise |  |  |
| on_screen | WORDED | no longer asked |  |  |
| on_screen | WORDED | not to be read out | open | tune |
| on_screen | WORDED | otherwise | being_read | read_question, tune |
| on_screen | TALKED_OVER | still asked |  | stop_speaking, read_again |
| on_screen | TALKED_OVER | otherwise |  |  |
| on_screen | ANSWER | settled already |  | notice |
| on_screen | ANSWER | an answer to a command |  |  |
| on_screen | ANSWER | no |  | discard_words, notice, answered |
| on_screen | ANSWER | yes |  | answer_words, answered |
| on_screen | ANSWER | number |  | correct_words, answered |
| on_screen | ANSWER | not understood, the first time or of several chats | being_read | notice, read_question, tune |
| on_screen | ANSWER | otherwise |  | notice |
| wording | ASKING | a question, but no chat yet | on_screen |  |
| wording | ASKING | no chat yet | none |  |
| wording | ASKING | nothing | none |  |
| wording | ASKING | something else, aloud | wording | put_question |
| wording | ASKING | something else | on_screen | put_question |
| wording | ASKING | the same, on screen alone | on_screen |  |
| wording | ASKING | otherwise |  |  |
| wording | WORDED | no longer asked |  |  |
| wording | WORDED | not to be read out | open | tune |
| wording | WORDED | otherwise | being_read | read_question, tune |
| wording | TALKED_OVER | still asked |  | stop_speaking, read_again |
| wording | TALKED_OVER | otherwise |  |  |
| wording | ANSWER | settled already |  | notice |
| wording | ANSWER | an answer to a command |  |  |
| wording | ANSWER | no |  | discard_words, notice, answered |
| wording | ANSWER | yes |  | answer_words, answered |
| wording | ANSWER | number |  | correct_words, answered |
| wording | ANSWER | not understood, the first time or of several chats | being_read | notice, read_question, tune |
| wording | ANSWER | otherwise |  | notice |
| being_read | ASKING | a question, but no chat yet | on_screen |  |
| being_read | ASKING | no chat yet | none |  |
| being_read | ASKING | nothing | none |  |
| being_read | ASKING | something else, aloud | wording | put_question |
| being_read | ASKING | something else | on_screen | put_question |
| being_read | ASKING | the same, on screen alone | on_screen |  |
| being_read | ASKING | otherwise |  |  |
| being_read | WORDED | no longer asked |  |  |
| being_read | WORDED | not to be read out | open | tune |
| being_read | WORDED | otherwise | being_read | read_question, tune |
| being_read | TALKED_OVER | still asked |  | stop_speaking, read_again |
| being_read | TALKED_OVER | otherwise |  |  |
| being_read | ANSWER | settled already |  | notice |
| being_read | ANSWER | an answer to a command |  |  |
| being_read | ANSWER | no |  | discard_words, notice, answered |
| being_read | ANSWER | yes |  | answer_words, answered |
| being_read | ANSWER | number |  | correct_words, answered |
| being_read | ANSWER | not understood, the first time or of several chats | being_read | notice, read_question, tune |
| being_read | ANSWER | otherwise |  | notice |
| being_read | NOT_SAID | another question |  |  |
| being_read | NOT_SAID | otherwise | open |  |
| being_read | HEARD_OUT | another question |  |  |
| being_read | HEARD_OUT | more to come |  |  |
| being_read | HEARD_OUT | it still sounds | dying_away | start_timer dying_away |
| being_read | HEARD_OUT | otherwise | open | tune |
| dying_away | ASKING | a question, but no chat yet | on_screen | stop_timer dying_away |
| dying_away | ASKING | no chat yet | none | stop_timer dying_away |
| dying_away | ASKING | nothing | none | stop_timer dying_away |
| dying_away | ASKING | something else, aloud | wording | stop_timer dying_away, put_question |
| dying_away | ASKING | something else | on_screen | stop_timer dying_away, put_question |
| dying_away | ASKING | the same, on screen alone | on_screen | stop_timer dying_away |
| dying_away | ASKING | otherwise |  |  |
| dying_away | WORDED | no longer asked |  |  |
| dying_away | WORDED | not to be read out | open | stop_timer dying_away, tune |
| dying_away | WORDED | otherwise | being_read | stop_timer dying_away, read_question, tune |
| dying_away | TALKED_OVER | still asked |  | stop_speaking, read_again |
| dying_away | TALKED_OVER | otherwise |  |  |
| dying_away | ANSWER | settled already |  | notice |
| dying_away | ANSWER | an answer to a command |  |  |
| dying_away | ANSWER | no |  | discard_words, notice, answered |
| dying_away | ANSWER | yes |  | answer_words, answered |
| dying_away | ANSWER | number |  | correct_words, answered |
| dying_away | ANSWER | not understood, the first time or of several chats | being_read | stop_timer dying_away, notice, read_question, tune |
| dying_away | ANSWER | otherwise |  | notice |
| dying_away | FADED |  | open | tune |
| open | ASKING | a question, but no chat yet | on_screen |  |
| open | ASKING | no chat yet | none |  |
| open | ASKING | nothing | none |  |
| open | ASKING | something else, aloud | wording | put_question |
| open | ASKING | something else | on_screen | put_question |
| open | ASKING | the same, on screen alone | on_screen |  |
| open | ASKING | otherwise |  |  |
| open | WORDED | no longer asked |  |  |
| open | WORDED | not to be read out | open | tune |
| open | WORDED | otherwise | being_read | read_question, tune |
| open | ANSWER | settled already |  | notice |
| open | ANSWER | an answer to a command |  |  |
| open | ANSWER | no |  | discard_words, notice, answered |
| open | ANSWER | yes |  | answer_words, answered |
| open | ANSWER | number |  | correct_words, answered |
| open | ANSWER | not understood, the first time or of several chats | being_read | notice, read_question, tune |
| open | ANSWER | otherwise |  | notice |

Ignored on purpose:

- none: NOT_SAID, HEARD_OUT, FADED, TALKED_OVER
- on_screen: NOT_SAID, HEARD_OUT, FADED
- wording: NOT_SAID, HEARD_OUT, FADED
- being_read: FADED
- dying_away: NOT_SAID, HEARD_OUT
- open: NOT_SAID, HEARD_OUT, FADED, TALKED_OVER

## turn

```mermaid
stateDiagram-v2
  [*] --> untouched
  untouched --> doubtful: CANCEL_SAID [in doubt]
  untouched --> cancelling: CANCEL_SAID [otherwise], CANCEL
  untouched --> untouched: KEEP_TURN
  doubtful --> doubtful: CANCEL_SAID [in doubt]
  doubtful --> cancelling: CANCEL_SAID [otherwise], CANCEL
  doubtful --> untouched: KEEP_TURN, TURNED
  cancelling --> doubtful_meanwhile: CANCEL_SAID [in doubt]
  cancelling --> cancelling: KEEP_TURN
  cancelling --> untouched: CANCEL_OVER
  doubtful_meanwhile --> doubtful_meanwhile: CANCEL_SAID [in doubt]
  doubtful_meanwhile --> cancelling: KEEP_TURN, TURNED
  doubtful_meanwhile --> doubtful: CANCEL_OVER
```

| In | At | If | Goes to | Does |
|---|---|---|---|---|
| untouched | CANCEL_SAID | no turn is running |  | stop_speaking, notice |
| untouched | CANCEL_SAID | in doubt | doubtful | stop_speaking, tune |
| untouched | CANCEL_SAID | otherwise | cancelling | stop_speaking, notice, cancel_turn |
| untouched | CANCEL |  | cancelling | notice, cancel_turn |
| untouched | KEEP_TURN |  | untouched | notice, tune |
| doubtful | CANCEL_SAID | no turn is running |  | stop_speaking, notice |
| doubtful | CANCEL_SAID | in doubt | doubtful | stop_speaking, tune |
| doubtful | CANCEL_SAID | otherwise | cancelling | stop_speaking, notice, cancel_turn |
| doubtful | CANCEL |  | cancelling | notice, cancel_turn |
| doubtful | KEEP_TURN |  | untouched | notice, tune |
| doubtful | TURNED |  | untouched |  |
| cancelling | CANCEL_SAID | no turn is running |  | stop_speaking, notice |
| cancelling | CANCEL_SAID | in doubt | doubtful_meanwhile | stop_speaking, tune |
| cancelling | CANCEL_SAID | otherwise |  | stop_speaking |
| cancelling | KEEP_TURN |  | cancelling | notice, tune |
| cancelling | CANCEL_OVER |  | untouched | notice, tune |
| doubtful_meanwhile | CANCEL_SAID | no turn is running |  | stop_speaking, notice |
| doubtful_meanwhile | CANCEL_SAID | in doubt | doubtful_meanwhile | stop_speaking, tune |
| doubtful_meanwhile | CANCEL_SAID | otherwise |  | stop_speaking |
| doubtful_meanwhile | KEEP_TURN |  | cancelling | notice, tune |
| doubtful_meanwhile | CANCEL_OVER |  | doubtful | notice, tune |
| doubtful_meanwhile | TURNED |  | cancelling |  |

Ignored on purpose:

- untouched: CANCEL_OVER, TURNED
- doubtful: CANCEL_OVER
- cancelling: CANCEL, TURNED
- doubtful_meanwhile: CANCEL

## speech

```mermaid
stateDiagram-v2
  state "any state" as any
  [*] --> silent
  any --> silent: HUNG_UP, PLAYED [otherwise], TAKEN_BACK [otherwise]
  silent --> preparing: SAY [only progress is left then], RELEASED [only progress is left then]
  any --> saying: SAY [otherwise], RELEASED [otherwise]
  preparing --> preparing: SAY [only progress is left then], RELEASED [only progress is left then], PREPARED [otherwise], PLAYED [only progress is left then], TAKEN_BACK [only progress is left then]
  preparing --> saying: PREPARED [something is heard then]
  saying --> saying: PLAYED [something is heard then], TAKEN_BACK [something is heard then]
  saying --> preparing: PLAYED [only progress is left then], TAKEN_BACK [only progress is left then]
```

| In | At | If | Goes to | Does |
|---|---|---|---|---|
| silent | STOP_SPEAKING |  |  | drop_held_back, turn_silent |
| silent | QUIET |  |  | turn_silent |
| silent | OVERTAKEN |  |  |  |
| silent | LEFT |  |  | turn_silent, notice |
| silent | HUNG_UP |  | silent |  |
| silent | TURNED |  |  |  |
| silent | SAY | quiet hours |  | turn_silent |
| silent | SAY | the button is held |  |  |
| silent | SAY | no call |  | turn_silent, notice |
| silent | SAY | only progress is left then | preparing | say |
| silent | SAY | otherwise | saying | say, tune |
| silent | RELEASED | nothing waits |  |  |
| silent | RELEASED | no call |  | turn_silent, notice |
| silent | RELEASED | only progress is left then | preparing | say |
| silent | RELEASED | otherwise | saying | say, tune |
| silent | PLAYED |  |  | look_again |
| preparing | STOP_SPEAKING |  |  | drop_held_back, stop, turn_silent |
| preparing | QUIET |  |  | stop, turn_silent |
| preparing | OVERTAKEN |  |  | stop, say_anew |
| preparing | LEFT |  |  | turn_silent, notice |
| preparing | HUNG_UP |  | silent | turn_silent |
| preparing | TURNED |  |  |  |
| preparing | SAY | quiet hours |  | turn_silent |
| preparing | SAY | the button is held |  |  |
| preparing | SAY | only progress is left then | preparing | say |
| preparing | SAY | otherwise | saying | say, tune |
| preparing | RELEASED | nothing waits |  |  |
| preparing | RELEASED | no call |  | turn_silent, notice |
| preparing | RELEASED | only progress is left then | preparing | say |
| preparing | RELEASED | otherwise | saying | say, tune |
| preparing | PREPARED | something is heard then | saying | tune |
| preparing | PREPARED | otherwise | preparing |  |
| preparing | PLAYED | only progress is left then | preparing | look_again, turn_silent |
| preparing | PLAYED | otherwise | silent | turn_silent, look_again |
| preparing | TAKEN_BACK | only progress is left then | preparing | stop, hold_back |
| preparing | TAKEN_BACK | otherwise | silent | stop, hold_back |
| saying | STOP_SPEAKING |  |  | drop_held_back, stop, turn_silent |
| saying | QUIET |  |  | stop, turn_silent |
| saying | OVERTAKEN |  |  | stop, say_anew |
| saying | LEFT |  |  | turn_silent, notice |
| saying | HUNG_UP |  | silent | turn_silent |
| saying | TURNED |  |  |  |
| saying | SAY | quiet hours |  | turn_silent |
| saying | SAY | the button is held |  |  |
| saying | SAY | otherwise | saying | say |
| saying | RELEASED | nothing waits |  |  |
| saying | RELEASED | no call |  | turn_silent, notice |
| saying | RELEASED | otherwise | saying | say |
| saying | PREPARED |  |  |  |
| saying | PLAYED | something is heard then | saying | look_again, turn_silent, answered_aloud, notice, heard_out |
| saying | PLAYED | only progress is left then | preparing | turn_silent, tune, answered_aloud, look_again, notice, heard_out |
| saying | PLAYED | otherwise | silent | turn_silent, tune, answered_aloud, look_again, notice, heard_out |
| saying | TAKEN_BACK | something is heard then | saying | stop, hold_back |
| saying | TAKEN_BACK | only progress is left then | preparing | stop, hold_back, tune |
| saying | TAKEN_BACK | otherwise | silent | stop, hold_back, tune |

Ignored on purpose:

- silent: PREPARED, TAKEN_BACK
- preparing: nothing
- saying: nothing

## microphone

```mermaid
stateDiagram-v2
  [*] --> idle
  idle --> holding: PRESS
  idle --> hands_free: HANDS_FREE_ON
  holding --> holding: PRESS
  holding --> idle: RELEASE, SLIDE_OFF, MICROPHONE_OFF
  hands_free --> idle: END_HANDS_FREE
  hands_free --> hearing: SPEECH_BEGAN [a question may be answered], SPEECH_BEGAN [a question is being read, and may be stopped], SPEECH_BEGAN [otherwise]
  hearing --> idle: END_HANDS_FREE
  hearing --> hearing: SPEECH_BEGAN [a question may be answered], SPEECH_BEGAN [a question is being read, and may be stopped], SPEECH_BEGAN [otherwise]
  hearing --> hands_free: SPEECH_ENDED [otherwise], CUT_SHORT
```

| In | At | If | Goes to | Does |
|---|---|---|---|---|
| idle | PRESS |  | holding | unlock, open_microphone |
| idle | AWAY |  |  | rest_held |
| idle | HANDS_FREE_ON |  | hands_free | unlock, begin_watch, wipe, tune |
| holding | PRESS |  | holding | unlock, open_microphone |
| holding | AWAY |  |  | rest_held |
| holding | RELEASE |  | idle | take_down, release_speech |
| holding | SLIDE_OFF |  | idle | discard_audio, notice, release_speech |
| holding | MICROPHONE_OFF |  | idle |  |
| hands_free | END_HANDS_FREE |  | idle | end_watch, discard_audio, stop_speaking, notice, leave_hands_free |
| hands_free | MUTE | as it was |  |  |
| hands_free | MUTE | otherwise |  | notice, tune |
| hands_free | AWAY |  |  | rest_held, tune |
| hands_free | SPEECH_BEGAN | a question may be answered | hearing | wipe |
| hands_free | SPEECH_BEGAN | a question is being read, and may be stopped | hearing | notice |
| hands_free | SPEECH_BEGAN | otherwise | hearing | wipe, go_on |
| hearing | END_HANDS_FREE |  | idle | end_watch, discard_audio, stop_speaking, drop_words, notice, leave_hands_free |
| hearing | MUTE | as it was |  |  |
| hearing | MUTE | otherwise |  | notice, tune |
| hearing | AWAY |  |  | rest_held, tune |
| hearing | SPEECH_BEGAN | a question may be answered | hearing | wipe |
| hearing | SPEECH_BEGAN | a question is being read, and may be stopped | hearing | notice |
| hearing | SPEECH_BEGAN | otherwise | hearing | wipe, go_on |
| hearing | SPEECH_ENDED | another utterance |  |  |
| hearing | SPEECH_ENDED | otherwise | hands_free | write_down, tune |
| hearing | CUT_SHORT |  | hands_free | drop_words, notice |

Ignored on purpose:

- idle: MUTE, SPEECH_BEGAN, SPEECH_ENDED, CUT_SHORT, END_HANDS_FREE, RELEASE, SLIDE_OFF, MICROPHONE_OFF
- holding: MUTE, SPEECH_BEGAN, SPEECH_ENDED, CUT_SHORT, END_HANDS_FREE, HANDS_FREE_ON
- hands_free: PRESS, RELEASE, SLIDE_OFF, HANDS_FREE_ON, MICROPHONE_OFF, SPEECH_ENDED, CUT_SHORT
- hearing: PRESS, RELEASE, SLIDE_OFF, HANDS_FREE_ON, MICROPHONE_OFF

## waiting

```mermaid
stateDiagram-v2
  state "any state" as any
  [*] --> idle
  any --> idle: REQUEST_SENT [no call, or not wanted], WORDS_DUE [it isn’t so any more], CANCEL_OVER [it was cancelled here], STOP_SPEAKING, QUIET, HUNG_UP
  any --> waiting: REQUEST_SENT [somebody is talking], REQUEST_SENT [otherwise]
```

| In | At | If | Goes to | Does |
|---|---|---|---|---|
| idle | REQUEST_SENT | no call, or not wanted | idle |  |
| idle | REQUEST_SENT | somebody is talking | waiting | start_timer words |
| idle | REQUEST_SENT | otherwise | waiting | tone, start_timer words |
| waiting | REQUEST_SENT | no call, or not wanted | idle | stop_timer words |
| waiting | REQUEST_SENT | somebody is talking | waiting | start_timer words |
| waiting | REQUEST_SENT | otherwise | waiting | tone, start_timer words |
| waiting | WORDS_DUE | it isn’t so any more | idle |  |
| waiting | WORDS_DUE | it isn’t the moment |  | start_timer words |
| waiting | WORDS_DUE | the agent may not have it yet |  | start_timer words |
| waiting | WORDS_DUE | it said what it does |  | say_anew, start_timer words |
| waiting | WORDS_DUE | otherwise |  | say_anew, start_timer words |
| waiting | PLAYED | the user heard something |  | start_timer words |
| waiting | PLAYED | otherwise |  |  |
| waiting | CANCEL_OVER | it was cancelled here | idle | stop_timer words |
| waiting | CANCEL_OVER | otherwise |  |  |
| waiting | STOP_SPEAKING |  | idle | stop_timer words |
| waiting | QUIET |  | idle | stop_timer words |
| waiting | HUNG_UP |  | idle | stop_timer words |

Ignored on purpose:

- idle: WORDS_DUE, PLAYED, CANCEL_OVER, STOP_SPEAKING, QUIET, HUNG_UP
- waiting: nothing
