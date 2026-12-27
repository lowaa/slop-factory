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
  dialling --> connected: LINK_OPENED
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
| dialling | LINK_OPENED |  | connected | use_call |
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
