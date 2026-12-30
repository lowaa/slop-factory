# button, long at work

## says “Yes”

- sends to 7 (queue): “Yes.”
- stops what is said
- ends what is heard
- speaking: none

## says “No”

- sends to 7 (queue): “No.”
- stops what is said
- ends what is heard
- speaking: none

## says “Stop”

- stops what is said
- ends what is heard
- notice: The agent is still working. To stop that, say “cancel” or use Cancel turn.
- speaking: none

## says “Cancel”
## says “Cancel the turn”

- cancels turn 10 of 7
- stops what is said
- ends what is heard
- notice: The turn was cancelled.
- speaking: none

## says “Never mind”

- sends to 7 (queue): “Never mind.”
- stops what is said
- ends what is heard
- speaking: none

## says “Start talking”

- sends to 7 (queue): “Start talking.”
- stops what is said
- ends what is heard
- speaking: none

## says “Dismiss that”

- sends to 7 (queue): “Dismiss that.”
- stops what is said
- ends what is heard
- speaking: none

## says “Dismiss all”

- sends to 7 (queue): “Dismiss all.”
- stops what is said
- ends what is heard
- speaking: none

## says “Discard that”

- sends to 7 (queue): “Discard that.”
- stops what is said
- ends what is heard
- speaking: none

## says “Discard”, too short to be sure of

- stops what is said
- ends what is heard
- says: “You said: Discard. Is that right?”
- question: doubts “Discard.”

## says “Delete that”

- sends to 7 (queue): “Delete that.”
- stops what is said
- ends what is heard
- speaking: none

## says “Send that”

- sends to 7 (queue): “Send that.”
- stops what is said
- ends what is heard
- speaking: none

## says “Send it”

- sends to 7 (queue): “Send it.”
- stops what is said
- ends what is heard
- speaking: none

## says “Send”, too short to be sure of
## says “Send”, unclear but sure enough for an answer
## says “Send”, too unclear

- stops what is said
- ends what is heard
- says: “You said: Send. Is that right?”
- question: doubts “Send.”

## says “Yes”, unclear but sure enough for an answer

- stops what is said
- ends what is heard
- says: “You said: Yes. Is that right?”
- question: doubts “Yes.”

## says “Help”, too short to be sure of

- stops what is said
- ends what is heard
- says: “You said: Help. Is that right?”
- question: doubts “Help.”

## says “What are we stuck on?”

- sends to 7 (queue): “What are we stuck on?”
- stops what is said
- ends what is heard
- speaking: none

## says “The second one”

- sends to 7 (queue): “The second one.”
- stops what is said
- ends what is heard
- speaking: none

## says “Switch to the planning chat”

- goes to 8
- stops what is said
- ends what is heard
- says: “Now in Slop Voice planning.”
- chat: 8
- connection to it: connecting
- page says: Now in Slop Voice planning.

## says “Switch to”

- sends to 7 (queue): “Switch to”
- stops what is said
- ends what is heard
- speaking: none

## says “Switch chats”

- goes to list
- stops what is said
- ends what is heard
- speaking: none

## says “More detail”

- sends to 7 (queue): “More detail.”
- stops what is said
- ends what is heard
- speaking: none

## says “Run the tests”

- sends to 7 (queue): “Run the tests.”
- stops what is said
- ends what is heard
- speaking: none

## says “Merge ticket 99”, in doubt

- stops what is said
- ends what is heard
- says: “You said: Merge ticket 99. There is no ticket 99. Is that right?”
- question: doubts “Merge ticket 99.”

## says “Hm”, too short to be sure of

- stops what is said
- ends what is heard
- says: “You said: Hm. Is that right?”
- question: doubts “Hm.”

## makes a sound with no words

- stops what is said
- ends what is heard
- notice: No words were heard, so nothing was sent. Try again.
- speaking: none

## can't be written down

- notice: Couldn’t write that down, so it wasn’t sent. Try again.

## presses the button

- stops what is said
- microphone: opening
- speaking: none

## lets go of the button
## slides off the button
## ends hands-free
## mutes
## unmutes
## taps yes
## taps no
## taps Send on what is held
## taps Dismiss
## taps Dismiss all
## opens the settings
## comes back from the settings
## puts the page out of sight
## a turn begins
## the chat is back
## Slop Voice goes deaf
## 2 minutes pass

- nothing

## starts hands-free

- stops what is said
- hangs up
- connects (hands_free, first)
- hands-free: on
- microphone: opening
- voice: opening
- speaking: none

## taps Stop speaking

- stops what is said
- speaking: none

## taps Read aloud

- stops what is said
- says (reply): “Two findings are left.”
- reading: yes

## taps Cancel turn

- cancels turn 10 of 7
- notice: The turn was cancelled.

## types and sends

- sends to 7 (queue): “Typed.”
- typed: “”

## goes to another chat

- goes to 9
- stops what is said
- says: “Now in Slop Factory review.”
- chat: 9
- connection to it: connecting
- page says: Now in Slop Factory review.

## leaves the page

- stops what is said
- hangs up
- chat: opening
- connection to it: none
- voice: closed
- speaking: none

## a reply comes

- stops what is said
- says (reply): “It is fixed.”
- reading: yes

## the chat is archived

- closed to talk: archived

## the chat is out of reach

- connection to it: reconnecting

## the chat is out of reach for 10 s

- connection to it: reconnecting
- cutOff: yes

## what is said ends
## what is said fails

- speaking: none

## Slop Voice is lost

- hangs up
- voice: lost
- typed: “”
- speaking: none
- 1 s later, connects (push_to_talk, recovery)
- 1 s later, voice: opening
