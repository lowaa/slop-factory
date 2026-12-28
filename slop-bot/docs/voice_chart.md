# What the Voice page is doing

Made from the chart itself (`slop-bot/web-console/src/voice/chart/`) by
`npx vitest run src/voice/chart/desk_chart.test.ts -u` in `slop-bot/web-console`.
Don't edit it: that test fails when it is stale.

The regions go on side by side, and an event is for all that have anything to do
with it. A state's moves are tried in order, and the first whose condition holds
is taken. "Does" is what the page (`voice_desk.ts`) then carries out, in that
order, and what comes of it is told to the chart as another event.

Three things have no state here, as they follow from all the rest: whether the
microphone listens (`listens`), whether what is said now is for the open question
(`isForAnswer`), and whether it is calm enough to tell of what is held
(`isCalm`). The page looks at the first after what may change it, and at the last
after everything; the second is looked at as the user begins to speak.

What isn't here at all: how words are understood, the outbox, the settings, which
prompts are still to be answered (`replies.ts`), and when the user last answered
or asked for another chat (`repeats.ts`).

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
  any --> idle: GO_TO
  idle --> idle: TURNED
  seeking --> idle: TURNED [more than a command was looked for], TURNED [otherwise], FOUND [the last search]
  asking --> idle: TURNED, ANSWER [yes, send it], ANSWER [no], ANSWER [all of them], ANSWER [only that one], ANSWER [for the agent], ANSWER [a chat], YES [something held], NO [the open question], AS_MESSAGE [the open question], PICK [the open question], SEND_HELD [asked about it], DISMISS_HELD [asked about it, and a tap], AWAY [the list it is about is gone], HANDS_FREE_OFF [asked over the list]
  asking --> seeking: ANSWER [yes, look for it], YES [something to look for]
```

| In | At | If | Goes to | Does |
|---|---|---|---|---|
| idle | RUN | in doubt | asking | look, notice, say_anew |
| idle | RUN | otherwise | seeking | look, seek |
| idle | MAKE_CHAT |  | seeking | look, seek |
| idle | ASK |  | asking | look, notice, say_anew |
| idle | GO_TO |  | idle | look, go |
| idle | TURNED |  | idle | look |
| idle | ASKING | just come to the chat |  | notice, say_anew |
| idle | ASKING | otherwise |  |  |
| seeking | RUN | in doubt | asking | look, notice, say_anew |
| seeking | RUN | otherwise | seeking | look, seek |
| seeking | MAKE_CHAT |  | seeking | look, seek |
| seeking | ASK |  | asking | look, notice, say_anew |
| seeking | GO_TO |  | idle | look, go |
| seeking | TURNED | more than a command was looked for | idle | look |
| seeking | TURNED | otherwise | idle | look |
| seeking | ASKING | just come to the chat |  | notice, say_anew |
| seeking | ASKING | otherwise |  |  |
| seeking | FOUND | the last search | idle | look, tell, notice, say_anew |
| seeking | FOUND | otherwise |  |  |
| asking | RUN | in doubt | asking | look, notice, say_anew |
| asking | RUN | otherwise | seeking | look, seek, stopped_choosing |
| asking | MAKE_CHAT |  | seeking | look, seek, stopped_choosing |
| asking | ASK |  | asking | look |
| asking | GO_TO |  | idle | look, go, stopped_choosing |
| asking | TURNED |  | idle | look, stopped_choosing |
| asking | ANSWER | yes, look for it | seeking | look, seek, answered |
| asking | ANSWER | yes, send it | idle | look, send_held, answered |
| asking | ANSWER | no | idle | look, answered, stopped_choosing, dismiss_held, hide_list |
| asking | ANSWER | all of them | idle | look, dismiss_held, answered |
| asking | ANSWER | only that one | idle | look, dismiss_held, answered |
| asking | ANSWER | for the agent | idle | look, send_words, answered, stopped_choosing, hide_list |
| asking | ANSWER | a chat | idle | stopped_choosing, look, go, answered |
| asking | ANSWER | another number |  | look, answered |
| asking | ANSWER | otherwise |  |  |
| asking | YES | something to look for | seeking | look, seek |
| asking | YES | something held | idle | look, send_held, dismiss_held |
| asking | YES | otherwise |  |  |
| asking | NO | the open question | idle | look, stopped_choosing, dismiss_held, hide_list |
| asking | NO | otherwise |  |  |
| asking | AS_MESSAGE | the open question | idle | look, send_words, stopped_choosing |
| asking | AS_MESSAGE | otherwise |  |  |
| asking | PICK | the open question | idle | look, go, stopped_choosing |
| asking | PICK | otherwise |  |  |
| asking | SEND_HELD | asked about it | idle | look |
| asking | SEND_HELD | otherwise |  |  |
| asking | DISMISS_HELD | asked about it, and a tap | idle | look |
| asking | DISMISS_HELD | otherwise |  |  |
| asking | AWAY | the list it is about is gone | idle | stopped_choosing, look |
| asking | AWAY | otherwise |  |  |
| asking | HANDS_FREE_OFF | asked over the list | idle | stopped_choosing, look |
| asking | HANDS_FREE_OFF | otherwise |  |  |
| asking | HUSH |  |  | look |

Ignored on purpose:

- idle: YES, NO, AS_MESSAGE, PICK, SEND_HELD, DISMISS_HELD, HUSH, ANSWER, AWAY, HANDS_FREE_OFF, FOUND
- seeking: YES, NO, AS_MESSAGE, PICK, SEND_HELD, DISMISS_HELD, HUSH, ANSWER, AWAY, HANDS_FREE_OFF
- asking: ASKING, FOUND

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
  on_screen --> being_read: WORDED [otherwise], ANSWER [a call for help], ANSWER [to be told aloud], ANSWER_DOUBTED [to be told aloud]
  wording --> open: WORDED [not to be read out]
  wording --> being_read: WORDED [otherwise], ANSWER [a call for help], ANSWER [to be told aloud], ANSWER_DOUBTED [to be told aloud]
  being_read --> on_screen: SELECT [otherwise]
  being_read --> open: WORDED [not to be read out], NOT_SAID [otherwise], HEARD_OUT [otherwise]
  being_read --> being_read: WORDED [otherwise], ANSWER [a call for help], ANSWER [to be told aloud], ANSWER_DOUBTED [to be told aloud]
  being_read --> dying_away: HEARD_OUT [it still sounds]
  dying_away --> on_screen: SELECT [otherwise]
  dying_away --> open: WORDED [not to be read out], FADED
  dying_away --> being_read: WORDED [otherwise], ANSWER [a call for help], ANSWER [to be told aloud], ANSWER_DOUBTED [to be told aloud]
  open --> open: WORDED [not to be read out]
  open --> being_read: WORDED [otherwise], ANSWER [a call for help], ANSWER [to be told aloud], ANSWER_DOUBTED [to be told aloud]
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
| none | ANSWER_DOUBTED |  |  | notice |
| on_screen | ASKING | a question, but no chat yet | on_screen |  |
| on_screen | ASKING | no chat yet | none |  |
| on_screen | ASKING | nothing | none |  |
| on_screen | ASKING | something else, aloud | wording | put_question |
| on_screen | ASKING | something else | on_screen | put_question |
| on_screen | ASKING | the same, on screen alone | on_screen |  |
| on_screen | ASKING | otherwise |  |  |
| on_screen | WORDED | no longer asked |  |  |
| on_screen | WORDED | not to be read out | open |  |
| on_screen | WORDED | otherwise | being_read | read_question |
| on_screen | ANSWER | settled already |  | notice |
| on_screen | ANSWER | a call for help | being_read | notice, read_question |
| on_screen | ANSWER | an answer to whether to cancel |  |  |
| on_screen | ANSWER | an answer to a command |  |  |
| on_screen | ANSWER | no |  | discard_words, notice, answered |
| on_screen | ANSWER | yes |  | answer_words, answered |
| on_screen | ANSWER | number |  | correct_words, answered |
| on_screen | ANSWER | to what waits, and not understood |  | notice |
| on_screen | ANSWER | to be told aloud | being_read | notice, read_question |
| on_screen | ANSWER | otherwise |  | notice |
| on_screen | ANSWER_DOUBTED | not to what is open |  | notice |
| on_screen | ANSWER_DOUBTED | to be told aloud | being_read | notice, read_question |
| on_screen | ANSWER_DOUBTED | otherwise |  | notice |
| wording | ASKING | a question, but no chat yet | on_screen |  |
| wording | ASKING | no chat yet | none |  |
| wording | ASKING | nothing | none |  |
| wording | ASKING | something else, aloud | wording | put_question |
| wording | ASKING | something else | on_screen | put_question |
| wording | ASKING | the same, on screen alone | on_screen |  |
| wording | ASKING | otherwise |  |  |
| wording | WORDED | no longer asked |  |  |
| wording | WORDED | not to be read out | open |  |
| wording | WORDED | otherwise | being_read | read_question |
| wording | ANSWER | settled already |  | notice |
| wording | ANSWER | a call for help | being_read | notice, read_question |
| wording | ANSWER | an answer to whether to cancel |  |  |
| wording | ANSWER | an answer to a command |  |  |
| wording | ANSWER | no |  | discard_words, notice, answered |
| wording | ANSWER | yes |  | answer_words, answered |
| wording | ANSWER | number |  | correct_words, answered |
| wording | ANSWER | to what waits, and not understood |  | notice |
| wording | ANSWER | to be told aloud | being_read | notice, read_question |
| wording | ANSWER | otherwise |  | notice |
| wording | ANSWER_DOUBTED | not to what is open |  | notice |
| wording | ANSWER_DOUBTED | to be told aloud | being_read | notice, read_question |
| wording | ANSWER_DOUBTED | otherwise |  | notice |
| being_read | SELECT | the same chat |  |  |
| being_read | SELECT | otherwise | on_screen |  |
| being_read | ASKING | a question, but no chat yet | on_screen |  |
| being_read | ASKING | no chat yet | none |  |
| being_read | ASKING | nothing | none |  |
| being_read | ASKING | something else, aloud | wording | put_question |
| being_read | ASKING | something else | on_screen | put_question |
| being_read | ASKING | the same, on screen alone | on_screen |  |
| being_read | ASKING | otherwise |  |  |
| being_read | WORDED | no longer asked |  |  |
| being_read | WORDED | not to be read out | open |  |
| being_read | WORDED | otherwise | being_read | read_question |
| being_read | TALKED_OVER | still asked, hands-free |  | read_again |
| being_read | TALKED_OVER | otherwise |  |  |
| being_read | ANSWER | settled already |  | notice |
| being_read | ANSWER | a call for help | being_read | notice, read_question |
| being_read | ANSWER | an answer to whether to cancel |  |  |
| being_read | ANSWER | an answer to a command |  |  |
| being_read | ANSWER | no |  | discard_words, notice, answered |
| being_read | ANSWER | yes |  | answer_words, answered |
| being_read | ANSWER | number |  | correct_words, answered |
| being_read | ANSWER | to what waits, and not understood |  | notice |
| being_read | ANSWER | to be told aloud | being_read | notice, read_question |
| being_read | ANSWER | otherwise |  | notice |
| being_read | ANSWER_DOUBTED | not to what is open |  | notice |
| being_read | ANSWER_DOUBTED | to be told aloud | being_read | notice, read_question |
| being_read | ANSWER_DOUBTED | otherwise |  | notice |
| being_read | NOT_SAID | another question |  |  |
| being_read | NOT_SAID | otherwise | open |  |
| being_read | HEARD_OUT | another question |  |  |
| being_read | HEARD_OUT | more to come |  |  |
| being_read | HEARD_OUT | it still sounds | dying_away | start_timer dying_away |
| being_read | HEARD_OUT | otherwise | open |  |
| dying_away | SELECT | the same chat |  |  |
| dying_away | SELECT | otherwise | on_screen | stop_timer dying_away |
| dying_away | ASKING | a question, but no chat yet | on_screen | stop_timer dying_away |
| dying_away | ASKING | no chat yet | none | stop_timer dying_away |
| dying_away | ASKING | nothing | none | stop_timer dying_away |
| dying_away | ASKING | something else, aloud | wording | stop_timer dying_away, put_question |
| dying_away | ASKING | something else | on_screen | stop_timer dying_away, put_question |
| dying_away | ASKING | the same, on screen alone | on_screen | stop_timer dying_away |
| dying_away | ASKING | otherwise |  |  |
| dying_away | WORDED | no longer asked |  |  |
| dying_away | WORDED | not to be read out | open | stop_timer dying_away |
| dying_away | WORDED | otherwise | being_read | stop_timer dying_away, read_question |
| dying_away | TALKED_OVER | still asked, hands-free |  | read_again |
| dying_away | TALKED_OVER | otherwise |  |  |
| dying_away | ANSWER | settled already |  | notice |
| dying_away | ANSWER | a call for help | being_read | stop_timer dying_away, notice, read_question |
| dying_away | ANSWER | an answer to whether to cancel |  |  |
| dying_away | ANSWER | an answer to a command |  |  |
| dying_away | ANSWER | no |  | discard_words, notice, answered |
| dying_away | ANSWER | yes |  | answer_words, answered |
| dying_away | ANSWER | number |  | correct_words, answered |
| dying_away | ANSWER | to what waits, and not understood |  | notice |
| dying_away | ANSWER | to be told aloud | being_read | stop_timer dying_away, notice, read_question |
| dying_away | ANSWER | otherwise |  | notice |
| dying_away | ANSWER_DOUBTED | not to what is open |  | notice |
| dying_away | ANSWER_DOUBTED | to be told aloud | being_read | stop_timer dying_away, notice, read_question |
| dying_away | ANSWER_DOUBTED | otherwise |  | notice |
| dying_away | FADED |  | open |  |
| open | ASKING | a question, but no chat yet | on_screen |  |
| open | ASKING | no chat yet | none |  |
| open | ASKING | nothing | none |  |
| open | ASKING | something else, aloud | wording | put_question |
| open | ASKING | something else | on_screen | put_question |
| open | ASKING | the same, on screen alone | on_screen |  |
| open | ASKING | otherwise |  |  |
| open | WORDED | no longer asked |  |  |
| open | WORDED | not to be read out | open |  |
| open | WORDED | otherwise | being_read | read_question |
| open | ANSWER | settled already |  | notice |
| open | ANSWER | a call for help | being_read | notice, read_question |
| open | ANSWER | an answer to whether to cancel |  |  |
| open | ANSWER | an answer to a command |  |  |
| open | ANSWER | no |  | discard_words, notice, answered |
| open | ANSWER | yes |  | answer_words, answered |
| open | ANSWER | number |  | correct_words, answered |
| open | ANSWER | to what waits, and not understood |  | notice |
| open | ANSWER | to be told aloud | being_read | notice, read_question |
| open | ANSWER | otherwise |  | notice |
| open | ANSWER_DOUBTED | not to what is open |  | notice |
| open | ANSWER_DOUBTED | to be told aloud | being_read | notice, read_question |
| open | ANSWER_DOUBTED | otherwise |  | notice |

Ignored on purpose:

- none: SELECT, WORDED, NOT_SAID, HEARD_OUT, FADED, TALKED_OVER
- on_screen: SELECT, NOT_SAID, HEARD_OUT, FADED, TALKED_OVER
- wording: SELECT, NOT_SAID, HEARD_OUT, FADED, TALKED_OVER
- being_read: FADED
- dying_away: NOT_SAID, HEARD_OUT
- open: SELECT, NOT_SAID, HEARD_OUT, FADED, TALKED_OVER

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
  cancelling --> untouched: CANCEL_OVER [said so, hands-free], CANCEL_OVER [otherwise]
  doubtful_meanwhile --> doubtful_meanwhile: CANCEL_SAID [in doubt]
  doubtful_meanwhile --> cancelling: KEEP_TURN, TURNED
  doubtful_meanwhile --> doubtful: CANCEL_OVER [said so, hands-free], CANCEL_OVER [otherwise]
```

| In | At | If | Goes to | Does |
|---|---|---|---|---|
| untouched | CANCEL_SAID | no turn is running |  | stop_speaking, notice |
| untouched | CANCEL_SAID | in doubt | doubtful | stop_speaking, look |
| untouched | CANCEL_SAID | otherwise | cancelling | stop_speaking, notice, cancel_turn |
| untouched | CANCEL |  | cancelling | notice, cancel_turn |
| untouched | KEEP_TURN |  | untouched | notice, look |
| doubtful | CANCEL_SAID | no turn is running |  | stop_speaking, notice |
| doubtful | CANCEL_SAID | in doubt | doubtful | stop_speaking, look |
| doubtful | CANCEL_SAID | otherwise | cancelling | stop_speaking, notice, cancel_turn, look |
| doubtful | CANCEL |  | cancelling | notice, cancel_turn, look |
| doubtful | KEEP_TURN |  | untouched | notice, look |
| doubtful | ANSWER | yes, to whether to |  | agree_to_cancel, answered |
| doubtful | ANSWER | no, to whether to |  | keep_turn, answered |
| doubtful | ANSWER | otherwise |  |  |
| doubtful | HUSH |  |  | look |
| doubtful | TURNED |  | untouched |  |
| cancelling | CANCEL_SAID | no turn is running |  | stop_speaking, notice |
| cancelling | CANCEL_SAID | in doubt | doubtful_meanwhile | stop_speaking, look |
| cancelling | CANCEL_SAID | otherwise |  | stop_speaking |
| cancelling | KEEP_TURN |  | cancelling | notice, look |
| cancelling | CANCEL_OVER | said so, hands-free | untouched | notice, say_anew |
| cancelling | CANCEL_OVER | otherwise | untouched | notice |
| doubtful_meanwhile | CANCEL_SAID | no turn is running |  | stop_speaking, notice |
| doubtful_meanwhile | CANCEL_SAID | in doubt | doubtful_meanwhile | stop_speaking, look |
| doubtful_meanwhile | CANCEL_SAID | otherwise |  | stop_speaking |
| doubtful_meanwhile | KEEP_TURN |  | cancelling | notice, look |
| doubtful_meanwhile | ANSWER | yes, to whether to |  | notice |
| doubtful_meanwhile | ANSWER | no, to whether to |  | keep_turn, answered |
| doubtful_meanwhile | ANSWER | otherwise |  |  |
| doubtful_meanwhile | HUSH |  |  | look |
| doubtful_meanwhile | CANCEL_OVER | said so, hands-free | doubtful | notice, say_anew |
| doubtful_meanwhile | CANCEL_OVER | otherwise | doubtful | notice |
| doubtful_meanwhile | TURNED |  | cancelling |  |

Ignored on purpose:

- untouched: ANSWER, HUSH, CANCEL_OVER, TURNED
- doubtful: CANCEL_OVER
- cancelling: CANCEL, ANSWER, HUSH, TURNED
- doubtful_meanwhile: CANCEL

## speech

```mermaid
stateDiagram-v2
  state "any state" as any
  [*] --> silent
  any --> silent: HUNG_UP, PLAYED [otherwise], GOES_ON [otherwise]
  silent --> preparing: SAY [only progress is left then], RELEASED [only progress is left then]
  any --> saying: SAY [otherwise], RELEASED [otherwise]
  preparing --> preparing: SAY [only progress is left then], RELEASED [only progress is left then], PREPARED [otherwise], PLAYED [only progress is left then], GOES_ON [only progress is left then]
  preparing --> saying: PREPARED [something is heard then]
  saying --> saying: PLAYED [something is heard then], GOES_ON [something is heard then]
  saying --> preparing: PLAYED [only progress is left then], GOES_ON [only progress is left then]
```

| In | At | If | Goes to | Does |
|---|---|---|---|---|
| silent | STOP_SPEAKING |  |  | turn_silent |
| silent | QUIET |  |  | turn_silent |
| silent | ASKING |  |  |  |
| silent | OVERTAKEN |  |  |  |
| silent | SAY_HELD | nothing is held back |  |  |
| silent | SAY_HELD | there may still be more |  |  |
| silent | SAY_HELD | otherwise |  | say_anew |
| silent | ANSWERED_BEFORE | another request |  |  |
| silent | ANSWERED_BEFORE | otherwise |  | turn_silent |
| silent | LEFT |  |  | turn_silent, notice |
| silent | HUNG_UP |  | silent |  |
| silent | TURNED |  |  |  |
| silent | SAY | there may be more to what it answers |  |  |
| silent | SAY | quiet hours |  | turn_silent |
| silent | SAY | the button is held |  |  |
| silent | SAY | no call |  | turn_silent, notice |
| silent | SAY | only progress is left then | preparing | say |
| silent | SAY | otherwise | saying | say |
| silent | RELEASED | nothing waits |  |  |
| silent | RELEASED | no call |  | turn_silent, notice |
| silent | RELEASED | only progress is left then | preparing | say |
| silent | RELEASED | otherwise | saying | say |
| silent | PLAYED |  |  | look_again |
| preparing | STOP_SPEAKING |  |  | stop, turn_silent |
| preparing | QUIET |  |  | stop, turn_silent |
| preparing | ASKING |  |  |  |
| preparing | OVERTAKEN |  |  | stop, say_anew |
| preparing | SAY_HELD | nothing is held back |  |  |
| preparing | SAY_HELD | there may still be more |  |  |
| preparing | SAY_HELD | otherwise |  | say_anew |
| preparing | ANSWERED_BEFORE | another request |  |  |
| preparing | ANSWERED_BEFORE | otherwise |  | turn_silent |
| preparing | LEFT |  |  | turn_silent, notice |
| preparing | HUNG_UP |  | silent | turn_silent |
| preparing | TURNED |  |  |  |
| preparing | SAY | there may be more to what it answers |  |  |
| preparing | SAY | quiet hours |  | turn_silent |
| preparing | SAY | the button is held |  |  |
| preparing | SAY | only progress is left then | preparing | say |
| preparing | SAY | otherwise | saying | say |
| preparing | RELEASED | nothing waits |  |  |
| preparing | RELEASED | no call |  | turn_silent, notice |
| preparing | RELEASED | only progress is left then | preparing | say |
| preparing | RELEASED | otherwise | saying | say |
| preparing | PREPARED | something is heard then | saying |  |
| preparing | PREPARED | otherwise | preparing |  |
| preparing | PLAYED | only progress is left then | preparing | look_again, turn_silent |
| preparing | PLAYED | otherwise | silent | turn_silent, look_again |
| preparing | GOES_ON | only progress is left then | preparing | stop |
| preparing | GOES_ON | otherwise | silent | stop |
| saying | STOP_SPEAKING |  |  | stop, turn_silent |
| saying | QUIET |  |  | stop, turn_silent |
| saying | ASKING |  |  | stop |
| saying | OVERTAKEN |  |  | stop, say_anew |
| saying | SAY_HELD | nothing is held back |  |  |
| saying | SAY_HELD | there may still be more |  |  |
| saying | SAY_HELD | otherwise |  | say_anew |
| saying | ANSWERED_BEFORE | another request |  |  |
| saying | ANSWERED_BEFORE | otherwise |  | turn_silent |
| saying | LEFT |  |  | turn_silent, notice |
| saying | HUNG_UP |  | silent | turn_silent |
| saying | TURNED |  |  |  |
| saying | SAY | there may be more to what it answers |  |  |
| saying | SAY | quiet hours |  | turn_silent |
| saying | SAY | the button is held |  |  |
| saying | SAY | otherwise | saying | say |
| saying | RELEASED | nothing waits |  |  |
| saying | RELEASED | no call |  | turn_silent, notice |
| saying | RELEASED | otherwise | saying | say |
| saying | PREPARED |  |  |  |
| saying | PLAYED | something is heard then | saying | look_again, turn_silent, answered_aloud, notice, heard_out |
| saying | PLAYED | only progress is left then | preparing | turn_silent, answered_aloud, look_again, notice, heard_out |
| saying | PLAYED | otherwise | silent | answered_aloud, turn_silent, look_again, notice, heard_out |
| saying | GOES_ON | something is heard then | saying | stop |
| saying | GOES_ON | only progress is left then | preparing | stop |
| saying | GOES_ON | otherwise | silent | stop |

Ignored on purpose:

- silent: PREPARED, GOES_ON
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
| idle | HANDS_FREE_ON |  | hands_free | unlock, begin_watch, wipe |
| holding | PRESS |  | holding | unlock, open_microphone |
| holding | AWAY |  |  | rest_held |
| holding | RELEASE |  | idle | take_down, release_speech |
| holding | SLIDE_OFF |  | idle | discard_audio, notice, release_speech |
| holding | MICROPHONE_OFF |  | idle | release_speech |
| hands_free | END_HANDS_FREE |  | idle | end_watch, discard_audio, stop_speaking, notice, leave_hands_free |
| hands_free | MUTE | as it was |  |  |
| hands_free | MUTE | otherwise |  | notice |
| hands_free | AWAY |  |  | rest_held |
| hands_free | SPEECH_BEGAN | a question may be answered | hearing | wipe |
| hands_free | SPEECH_BEGAN | a question is being read, and may be stopped | hearing | notice |
| hands_free | SPEECH_BEGAN | otherwise | hearing | wipe, go_on |
| hearing | END_HANDS_FREE |  | idle | end_watch, discard_audio, stop_speaking, drop_words, notice, leave_hands_free |
| hearing | MUTE | as it was |  |  |
| hearing | MUTE | otherwise |  | notice |
| hearing | AWAY |  |  | rest_held |
| hearing | SPEECH_BEGAN | a question may be answered | hearing | wipe |
| hearing | SPEECH_BEGAN | a question is being read, and may be stopped | hearing | notice |
| hearing | SPEECH_BEGAN | otherwise | hearing | wipe, go_on |
| hearing | SPEECH_ENDED | another utterance |  |  |
| hearing | SPEECH_ENDED | otherwise | hands_free | write_down |
| hearing | CUT_SHORT |  | hands_free | drop_words, notice |

Ignored on purpose:

- idle: MUTE, SPEECH_BEGAN, SPEECH_ENDED, CUT_SHORT, END_HANDS_FREE, RELEASE, SLIDE_OFF, MICROPHONE_OFF
- holding: MUTE, SPEECH_BEGAN, SPEECH_ENDED, CUT_SHORT, END_HANDS_FREE, HANDS_FREE_ON
- hands_free: PRESS, RELEASE, SLIDE_OFF, HANDS_FREE_ON, MICROPHONE_OFF, SPEECH_ENDED, CUT_SHORT
- hearing: PRESS, RELEASE, SLIDE_OFF, HANDS_FREE_ON, MICROPHONE_OFF

## request

```mermaid
stateDiagram-v2
  state "any state" as any
  [*] --> nothing_asked
  any --> being_said: GOES_ON
  any --> nothing_asked: GONE_ELSEWHERE, ALOUD [otherwise]
  being_said --> being_said: WENT_ON [more is being said then]
  being_said --> said: WENT_ON [otherwise]
  may_go_on --> may_go_on: NO_MORE [it may go on then]
  may_go_on --> said: NO_MORE [otherwise]
  said --> may_go_on: TAKEN_UP [maybe stop, and it may go on then], TAKEN_UP [about what is held, and it may go on then], TAKEN_UP [maybe half a command, and it may go on then]
  said --> said: TAKEN_UP [maybe stop], TAKEN_UP [about what is held], TAKEN_UP [maybe half a command]
```

| In | At | If | Goes to | Does |
|---|---|---|---|---|
| nothing_asked | WRITTEN | stop, over a question |  | stop_speaking, give_answer |
| nothing_asked | WRITTEN | stop, over a question that is gone |  | notice |
| nothing_asked | WRITTEN | something else over a question |  | talked_over, notice |
| nothing_asked | WRITTEN | the question’s own yes |  | doubt_answer |
| nothing_asked | WRITTEN | no answer in it |  |  |
| nothing_asked | WRITTEN | a call for help |  | give_answer |
| nothing_asked | WRITTEN | an answer that may not be the user’s |  | doubt_answer |
| nothing_asked | WRITTEN | about what is held, whatever is asked |  | dismiss_held |
| nothing_asked | WRITTEN | an answer |  | give_answer |
| nothing_asked | WRITTEN | the page’s own voice |  | went_on |
| nothing_asked | WRITTEN | not the user’s to act on |  | hold, went_on |
| nothing_asked | WRITTEN | cancel, with only what is held to end |  | went_on |
| nothing_asked | WRITTEN | no words, by an open microphone |  | went_on |
| nothing_asked | WRITTEN | no words |  | notice, went_on |
| nothing_asked | WRITTEN | cancel |  | cancel_spoken, went_on |
| nothing_asked | WRITTEN | quiet |  | stop_speaking, notice, went_on |
| nothing_asked | WRITTEN | more detail on what was read last |  | read_more, went_on |
| nothing_asked | WRITTEN | by the button |  | obey |
| nothing_asked | WRITTEN | otherwise |  | went_on |
| nothing_asked | SENT_ANYWAY | no words, by an open microphone |  |  |
| nothing_asked | SENT_ANYWAY | no words |  | notice |
| nothing_asked | SENT_ANYWAY | cancel |  | cancel_spoken |
| nothing_asked | SENT_ANYWAY | quiet |  | stop_speaking, notice |
| nothing_asked | SENT_ANYWAY | more detail on what was read last |  | read_more |
| nothing_asked | SENT_ANYWAY | otherwise |  | obey |
| nothing_asked | GOES_ON |  | being_said | take_back |
| nothing_asked | GONE_ELSEWHERE |  | nothing_asked | stop_waiting |
| nothing_asked | WENT_ON | no part of a request |  |  |
| nothing_asked | WENT_ON | otherwise |  | take_up, say_held |
| nothing_asked | TAKEN_UP | maybe stop |  | stop_speaking, wait_for_more, hold, notice, obey_about_held |
| nothing_asked | TAKEN_UP | about what is held |  | wait_for_more, obey_about_held, notice, hold |
| nothing_asked | TAKEN_UP | brief |  | name_or_hold |
| nothing_asked | TAKEN_UP | made up |  | hold |
| nothing_asked | TAKEN_UP | the last answer again |  | answered, hold |
| nothing_asked | TAKEN_UP | a choice for the page, which asks none |  | hold |
| nothing_asked | TAKEN_UP | maybe half a command |  | wait_for_more, hold, notice, obey_about_held |
| nothing_asked | TAKEN_UP | otherwise |  | obey |
| nothing_asked | NO_MORE |  |  | hold, notice, obey_about_held |
| being_said | WRITTEN | stop, over a question |  | stop_speaking, give_answer |
| being_said | WRITTEN | stop, over a question that is gone |  | notice |
| being_said | WRITTEN | something else over a question |  | talked_over, notice |
| being_said | WRITTEN | the question’s own yes |  | doubt_answer |
| being_said | WRITTEN | no answer in it |  |  |
| being_said | WRITTEN | a call for help |  | give_answer |
| being_said | WRITTEN | an answer that may not be the user’s |  | doubt_answer |
| being_said | WRITTEN | about what is held, whatever is asked |  | dismiss_held |
| being_said | WRITTEN | an answer |  | give_answer |
| being_said | WRITTEN | the page’s own voice |  | went_on |
| being_said | WRITTEN | not the user’s to act on |  | hold, went_on |
| being_said | WRITTEN | cancel, with only what is held to end |  | went_on |
| being_said | WRITTEN | no words, by an open microphone |  | went_on |
| being_said | WRITTEN | no words |  | notice, went_on |
| being_said | WRITTEN | cancel |  | cancel_spoken, went_on |
| being_said | WRITTEN | quiet |  | stop_speaking, notice, went_on |
| being_said | WRITTEN | more detail on what was read last |  | read_more, went_on |
| being_said | WRITTEN | by the button |  | obey |
| being_said | WRITTEN | otherwise |  | went_on |
| being_said | SENT_ANYWAY | no words, by an open microphone |  |  |
| being_said | SENT_ANYWAY | no words |  | notice |
| being_said | SENT_ANYWAY | cancel |  | cancel_spoken |
| being_said | SENT_ANYWAY | quiet |  | stop_speaking, notice |
| being_said | SENT_ANYWAY | more detail on what was read last |  | read_more |
| being_said | SENT_ANYWAY | otherwise |  | obey |
| being_said | GOES_ON |  | being_said | take_back |
| being_said | UNSENT |  |  |  |
| being_said | GONE_ELSEWHERE |  | nothing_asked | stop_waiting |
| being_said | ASKED_ABOUT | another request |  |  |
| being_said | ASKED_ABOUT | to be heard |  |  |
| being_said | ASKED_ABOUT | otherwise |  |  |
| being_said | ALOUD | another request |  |  |
| being_said | ALOUD | a question |  |  |
| being_said | ALOUD | otherwise | nothing_asked |  |
| being_said | WENT_ON | no part of a request |  |  |
| being_said | WENT_ON | more is being said then | being_said | say_held, take_up |
| being_said | WENT_ON | otherwise | said | take_up, say_held |
| being_said | TAKEN_UP | maybe stop |  | stop_speaking, wait_for_more, hold, notice, obey_about_held |
| being_said | TAKEN_UP | about what is held |  | wait_for_more, hold, notice, obey_about_held |
| being_said | TAKEN_UP | brief |  | name_or_hold |
| being_said | TAKEN_UP | made up |  | hold |
| being_said | TAKEN_UP | the last answer again |  | answered, hold |
| being_said | TAKEN_UP | a choice for the page, which asks none |  | hold |
| being_said | TAKEN_UP | maybe half a command |  | wait_for_more, hold, notice, obey_about_held |
| being_said | TAKEN_UP | otherwise |  | obey |
| being_said | NO_MORE |  |  | hold, notice, obey_about_held |
| may_go_on | WRITTEN | stop, over a question |  | stop_speaking, give_answer |
| may_go_on | WRITTEN | stop, over a question that is gone |  | notice |
| may_go_on | WRITTEN | something else over a question |  | talked_over, notice |
| may_go_on | WRITTEN | the question’s own yes |  | doubt_answer |
| may_go_on | WRITTEN | no answer in it |  |  |
| may_go_on | WRITTEN | a call for help |  | give_answer |
| may_go_on | WRITTEN | an answer that may not be the user’s |  | doubt_answer |
| may_go_on | WRITTEN | about what is held, whatever is asked |  | dismiss_held |
| may_go_on | WRITTEN | an answer |  | give_answer |
| may_go_on | WRITTEN | the page’s own voice |  | went_on |
| may_go_on | WRITTEN | not the user’s to act on |  | hold, went_on |
| may_go_on | WRITTEN | cancel, with only what is held to end |  | went_on |
| may_go_on | WRITTEN | no words, by an open microphone |  | went_on |
| may_go_on | WRITTEN | no words |  | notice, went_on |
| may_go_on | WRITTEN | cancel |  | cancel_spoken, went_on |
| may_go_on | WRITTEN | quiet |  | stop_speaking, notice, went_on |
| may_go_on | WRITTEN | more detail on what was read last |  | read_more, went_on |
| may_go_on | WRITTEN | by the button |  | obey |
| may_go_on | WRITTEN | otherwise |  | went_on |
| may_go_on | SENT_ANYWAY | no words, by an open microphone |  |  |
| may_go_on | SENT_ANYWAY | no words |  | notice |
| may_go_on | SENT_ANYWAY | cancel |  | cancel_spoken |
| may_go_on | SENT_ANYWAY | quiet |  | stop_speaking, notice |
| may_go_on | SENT_ANYWAY | more detail on what was read last |  | read_more |
| may_go_on | SENT_ANYWAY | otherwise |  | obey |
| may_go_on | GOES_ON |  | being_said | stop_waiting, take_back |
| may_go_on | GONE_ELSEWHERE |  | nothing_asked | stop_waiting |
| may_go_on | ASKED_ABOUT | another request |  |  |
| may_go_on | ASKED_ABOUT | to be heard |  |  |
| may_go_on | ASKED_ABOUT | otherwise |  |  |
| may_go_on | ALOUD | another request |  |  |
| may_go_on | ALOUD | a question |  |  |
| may_go_on | ALOUD | otherwise | nothing_asked |  |
| may_go_on | WENT_ON | no part of a request |  |  |
| may_go_on | WENT_ON | otherwise |  | take_up, say_held |
| may_go_on | TAKEN_UP | maybe stop |  | stop_speaking, hold, wait_for_more, notice, obey_about_held |
| may_go_on | TAKEN_UP | about what is held |  | obey_about_held, wait_for_more, notice, hold |
| may_go_on | TAKEN_UP | brief |  | name_or_hold |
| may_go_on | TAKEN_UP | made up |  | hold |
| may_go_on | TAKEN_UP | the last answer again |  | answered, hold |
| may_go_on | TAKEN_UP | a choice for the page, which asks none |  | hold |
| may_go_on | TAKEN_UP | maybe half a command |  | hold, wait_for_more, notice, obey_about_held |
| may_go_on | TAKEN_UP | otherwise |  | obey |
| may_go_on | NO_MORE | it may go on then | may_go_on | hold, notice, obey_about_held |
| may_go_on | NO_MORE | otherwise | said | hold, notice, obey_about_held |
| said | WRITTEN | stop, over a question |  | stop_speaking, give_answer |
| said | WRITTEN | stop, over a question that is gone |  | notice |
| said | WRITTEN | something else over a question |  | talked_over, notice |
| said | WRITTEN | the question’s own yes |  | doubt_answer |
| said | WRITTEN | no answer in it |  |  |
| said | WRITTEN | a call for help |  | give_answer |
| said | WRITTEN | an answer that may not be the user’s |  | doubt_answer |
| said | WRITTEN | about what is held, whatever is asked |  | dismiss_held |
| said | WRITTEN | an answer |  | give_answer |
| said | WRITTEN | the page’s own voice |  | went_on |
| said | WRITTEN | not the user’s to act on |  | hold, went_on |
| said | WRITTEN | cancel, with only what is held to end |  | went_on |
| said | WRITTEN | no words, by an open microphone |  | went_on |
| said | WRITTEN | no words |  | notice, went_on |
| said | WRITTEN | cancel |  | cancel_spoken, went_on |
| said | WRITTEN | quiet |  | stop_speaking, notice, went_on |
| said | WRITTEN | more detail on what was read last |  | read_more, went_on |
| said | WRITTEN | by the button |  | obey |
| said | WRITTEN | otherwise |  | went_on |
| said | SENT_ANYWAY | no words, by an open microphone |  |  |
| said | SENT_ANYWAY | no words |  | notice |
| said | SENT_ANYWAY | cancel |  | cancel_spoken |
| said | SENT_ANYWAY | quiet |  | stop_speaking, notice |
| said | SENT_ANYWAY | more detail on what was read last |  | read_more |
| said | SENT_ANYWAY | otherwise |  | obey |
| said | GOES_ON |  | being_said | take_back |
| said | GONE_ELSEWHERE |  | nothing_asked | stop_waiting |
| said | ASKED_ABOUT | another request |  |  |
| said | ASKED_ABOUT | to be heard |  |  |
| said | ASKED_ABOUT | otherwise |  |  |
| said | ALOUD | another request |  |  |
| said | ALOUD | a question |  |  |
| said | ALOUD | otherwise | nothing_asked | turn_silent |
| said | WENT_ON | no part of a request |  |  |
| said | WENT_ON | otherwise |  | take_up, say_held |
| said | TAKEN_UP | maybe stop, and it may go on then | may_go_on | stop_speaking, wait_for_more |
| said | TAKEN_UP | maybe stop | said | stop_speaking, wait_for_more, hold, notice, obey_about_held |
| said | TAKEN_UP | about what is held, and it may go on then | may_go_on | wait_for_more |
| said | TAKEN_UP | about what is held | said | wait_for_more, hold, notice, obey_about_held |
| said | TAKEN_UP | brief |  | name_or_hold |
| said | TAKEN_UP | made up |  | hold |
| said | TAKEN_UP | the last answer again |  | answered, hold |
| said | TAKEN_UP | a choice for the page, which asks none |  | hold |
| said | TAKEN_UP | maybe half a command, and it may go on then | may_go_on | wait_for_more |
| said | TAKEN_UP | maybe half a command | said | wait_for_more, hold, notice, obey_about_held |
| said | TAKEN_UP | otherwise |  | obey |
| said | NO_MORE |  |  | hold, notice, obey_about_held |

Ignored on purpose:

- nothing_asked: UNSENT, ASKED_ABOUT, ALOUD
- being_said: nothing
- may_go_on: UNSENT
- said: UNSENT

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

## held

```mermaid
stateDiagram-v2
  state "any state" as any
  [*] --> not_told
  any --> not_told: SEND_HELD [still there], DISMISS_HELD, ASKED_ELSE [otherwise]
  not_told --> due: CALM
  due --> not_told: STIR
  due --> told: NEWS_DUE
```

| In | At | If | Goes to | Does |
|---|---|---|---|---|
| not_told | ABOUT_HELD | dismiss |  | dismiss_held |
| not_told | ABOUT_HELD | gone by now |  | tell |
| not_told | ABOUT_HELD | a command is still open |  | notice |
| not_told | ABOUT_HELD | dismiss, perhaps |  | ask |
| not_told | ABOUT_HELD | otherwise |  | ask |
| not_told | CLEAR_DUE |  |  | stop_clearing |
| not_told | SHOW_HELD |  |  | stop_clearing, start_clearing |
| not_told | REST_HELD |  |  | stop_clearing, start_clearing |
| not_told | GONE_ELSEWHERE |  |  | stop_clearing |
| not_told | HOLD | said in another chat |  |  |
| not_told | HOLD | most likely nobody’s |  |  |
| not_told | HOLD | otherwise |  | start_clearing, stop_speaking, stop_clearing |
| not_told | SEND_HELD | for the page, in another chat |  | notice |
| not_told | SEND_HELD | still there | not_told | stop_clearing, unlock, notice, take_for_usual, send_anyway |
| not_told | SEND_HELD | otherwise |  |  |
| not_told | DISMISS_HELD |  | not_told | tell, stop_clearing |
| not_told | ASKED_ELSE | something is held |  |  |
| not_told | ASKED_ELSE | otherwise | not_told |  |
| not_told | CALM |  | due | start_timer news |
| due | ABOUT_HELD | dismiss |  | dismiss_held |
| due | ABOUT_HELD | gone by now |  | tell |
| due | ABOUT_HELD | a command is still open |  | notice |
| due | ABOUT_HELD | dismiss, perhaps |  | ask |
| due | ABOUT_HELD | otherwise |  | ask |
| due | CLEAR_DUE |  |  | stop_clearing |
| due | SHOW_HELD |  |  |  |
| due | REST_HELD |  |  | stop_clearing, start_clearing |
| due | GONE_ELSEWHERE |  |  | stop_clearing |
| due | HOLD | said in another chat |  |  |
| due | HOLD | most likely nobody’s |  |  |
| due | HOLD | otherwise |  | start_clearing, stop_speaking |
| due | SEND_HELD | for the page, in another chat |  | notice |
| due | SEND_HELD | still there | not_told | stop_clearing, stop_timer news, unlock, notice, take_for_usual, send_anyway |
| due | SEND_HELD | otherwise |  |  |
| due | DISMISS_HELD |  | not_told | stop_clearing, stop_timer news, tell |
| due | ASKED_ELSE | something is held |  |  |
| due | ASKED_ELSE | otherwise | not_told | stop_timer news |
| due | STIR |  | not_told | stop_timer news |
| due | NEWS_DUE |  | told | say_anew |
| told | ABOUT_HELD | dismiss |  | dismiss_held |
| told | ABOUT_HELD | gone by now |  | tell |
| told | ABOUT_HELD | a command is still open |  | notice |
| told | ABOUT_HELD | dismiss, perhaps |  | ask |
| told | ABOUT_HELD | otherwise |  | ask |
| told | CLEAR_DUE |  |  | stop_clearing |
| told | SHOW_HELD |  |  |  |
| told | REST_HELD |  |  | stop_clearing, start_clearing |
| told | GONE_ELSEWHERE |  |  | stop_clearing |
| told | HOLD | said in another chat |  |  |
| told | HOLD | most likely nobody’s |  |  |
| told | HOLD | otherwise |  | start_clearing, stop_speaking |
| told | SEND_HELD | for the page, in another chat |  | notice |
| told | SEND_HELD | still there | not_told | stop_clearing, unlock, notice, take_for_usual, send_anyway |
| told | SEND_HELD | otherwise |  |  |
| told | DISMISS_HELD |  | not_told | stop_clearing, tell |
| told | ASKED_ELSE | something is held |  |  |
| told | ASKED_ELSE | otherwise | not_told |  |

Ignored on purpose:

- not_told: STIR, NEWS_DUE
- due: CALM
- told: CALM, STIR, NEWS_DUE
