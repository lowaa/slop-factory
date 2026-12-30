# button, reply read

## says “Yes”

- sends to 7 (start): “Yes.”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “No”

- sends to 7 (start): “No.”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “Stop”
## says “Cancel”

- stops what is said
- ends what is heard
- notice: Nothing was sent.
- speaking: none
- reading: none

## says “Cancel the turn”

- stops what is said
- ends what is heard
- notice: The agent wasn’t working on anything, so nothing was cancelled.
- speaking: none
- reading: none

## says “Never mind”

- sends to 7 (start): “Never mind.”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “Start talking”

- sends to 7 (start): “Start talking.”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “Dismiss that”

- sends to 7 (start): “Dismiss that.”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “Dismiss all”

- sends to 7 (start): “Dismiss all.”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “Discard that”

- sends to 7 (start): “Discard that.”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “Discard”, too short to be sure of

- stops what is said
- ends what is heard
- says: “You said: Discard. Is that right?”
- question: doubts “Discard.”
- reading: none

## says “Delete that”

- sends to 7 (start): “Delete that.”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “Send that”

- sends to 7 (start): “Send that.”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “Send it”

- sends to 7 (start): “Send it.”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “Send”, too short to be sure of
## says “Send”, unclear but sure enough for an answer
## says “Send”, too unclear

- stops what is said
- ends what is heard
- says: “You said: Send. Is that right?”
- question: doubts “Send.”
- reading: none

## says “Yes”, unclear but sure enough for an answer

- stops what is said
- ends what is heard
- says: “You said: Yes. Is that right?”
- question: doubts “Yes.”
- reading: none

## says “Help”, too short to be sure of

- stops what is said
- ends what is heard
- says: “You said: Help. Is that right?”
- question: doubts “Help.”
- reading: none

## says “What are we stuck on?”

- sends to 7 (start): “What are we stuck on?”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “The second one”

- sends to 7 (start): “The second one.”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “Switch to the planning chat”

- goes to 8
- stops what is said
- ends what is heard
- says: “Now in Slop Voice planning.”
- chat: 8
- connection to it: connecting
- page says: Now in Slop Voice planning.
- reading: none

## says “Switch to”

- sends to 7 (start): “Switch to”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “Switch chats”

- goes to list
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “More detail”

- stops what is said
- ends what is heard
- says (reply): “It is fixed.”

## says “Run the tests”

- sends to 7 (start): “Run the tests.”
- stops what is said
- ends what is heard
- speaking: none
- reading: none

## says “Merge ticket 99”, in doubt

- stops what is said
- ends what is heard
- says: “You said: Merge ticket 99. There is no ticket 99. Is that right?”
- question: doubts “Merge ticket 99.”
- reading: none

## says “Hm”, too short to be sure of

- stops what is said
- ends what is heard
- says: “You said: Hm. Is that right?”
- question: doubts “Hm.”
- reading: none

## makes a sound with no words

- stops what is said
- ends what is heard
- notice: No words were heard, so nothing was sent. Try again.
- speaking: none
- reading: none

## can't be written down

- notice: Couldn’t write that down, so it wasn’t sent. Try again.

## presses the button

- stops what is said
- microphone: opening
- speaking: none
- reading: none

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
## a reply comes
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
- reading: none

## taps Stop speaking

- stops what is said
- speaking: none
- reading: none

## taps Read aloud

- stops what is said
- says (reply): “Two findings are left.”

## taps Cancel turn

- cancels turn 10 of 7
- notice: The turn was cancelled.

## types and sends

- sends to 7 (start): “Typed.”
- typed: “”

## goes to another chat

- goes to 9
- stops what is said
- says: “Now in Slop Factory review.”
- chat: 9
- connection to it: connecting
- page says: Now in Slop Factory review.
- reading: none

## leaves the page

- stops what is said
- hangs up
- chat: opening
- connection to it: none
- voice: closed
- speaking: none
- reading: none

## the chat is archived

- closed to talk: archived

## the chat is out of reach

- connection to it: reconnecting

## the chat is out of reach for 10 s

- connection to it: reconnecting
- cutOff: yes

## what is said ends

- speaking: none
- reading: none

## what is said fails

- not read out: 11
- notice: Couldn’t read the reply aloud. It’s on screen.
- speaking: none
- reading: none

## Slop Voice is lost

- hangs up
- voice: lost
- typed: “”
- not read out: 11
- notice: Couldn’t read the reply aloud. It’s on screen.
- speaking: none
- reading: none
- 1 s later, connects (push_to_talk, recovery)
- 1 s later, voice: opening
