# button, holding

## says “Yes”

- sends to 7 (start): “Yes.”
- ends what is heard
- microphone: off

## says “No”

- sends to 7 (start): “No.”
- ends what is heard
- microphone: off

## says “Stop”
## says “Cancel”

- ends what is heard
- microphone: off
- notice: Nothing was sent.

## says “Cancel the turn”

- ends what is heard
- microphone: off
- notice: The agent wasn’t working on anything, so nothing was cancelled.

## says “Never mind”

- sends to 7 (start): “Never mind.”
- ends what is heard
- microphone: off

## says “Start talking”

- sends to 7 (start): “Start talking.”
- ends what is heard
- microphone: off

## says “Dismiss that”

- sends to 7 (start): “Dismiss that.”
- ends what is heard
- microphone: off

## says “Dismiss all”

- sends to 7 (start): “Dismiss all.”
- ends what is heard
- microphone: off

## says “Discard that”

- sends to 7 (start): “Discard that.”
- ends what is heard
- microphone: off

## says “Discard”, too short to be sure of

- ends what is heard
- says: “You said: Discard. Is that right?”
- microphone: off
- question: doubts “Discard.”
- speaking: yes

## says “Delete that”

- sends to 7 (start): “Delete that.”
- ends what is heard
- microphone: off

## says “Send that”

- sends to 7 (start): “Send that.”
- ends what is heard
- microphone: off

## says “Send it”

- sends to 7 (start): “Send it.”
- ends what is heard
- microphone: off

## says “Send”, too short to be sure of
## says “Send”, unclear but sure enough for an answer
## says “Send”, too unclear

- ends what is heard
- says: “You said: Send. Is that right?”
- microphone: off
- question: doubts “Send.”
- speaking: yes

## says “Yes”, unclear but sure enough for an answer

- ends what is heard
- says: “You said: Yes. Is that right?”
- microphone: off
- question: doubts “Yes.”
- speaking: yes

## says “Help”, too short to be sure of

- ends what is heard
- says: “You said: Help. Is that right?”
- microphone: off
- question: doubts “Help.”
- speaking: yes

## says “What are we stuck on?”

- sends to 7 (start): “What are we stuck on?”
- ends what is heard
- microphone: off

## says “The second one”

- sends to 7 (start): “The second one.”
- ends what is heard
- microphone: off

## says “Switch to the planning chat”

- goes to 8
- ends what is heard
- says: “Now in Slop Voice planning.”
- chat: 8
- connection to it: connecting
- microphone: off
- page says: Now in Slop Voice planning.
- speaking: yes

## says “Switch to”

- sends to 7 (start): “Switch to”
- ends what is heard
- microphone: off

## says “Switch chats”

- goes to list
- ends what is heard
- microphone: off

## says “More detail”

- sends to 7 (start): “More detail.”
- ends what is heard
- microphone: off

## says “Run the tests”

- sends to 7 (start): “Run the tests.”
- ends what is heard
- microphone: off

## says “Merge ticket 99”, in doubt

- ends what is heard
- says: “You said: Merge ticket 99. There is no ticket 99. Is that right?”
- microphone: off
- question: doubts “Merge ticket 99.”
- speaking: yes

## says “Hm”, too short to be sure of

- ends what is heard
- says: “You said: Hm. Is that right?”
- microphone: off
- question: doubts “Hm.”
- speaking: yes

## makes a sound with no words

- ends what is heard
- microphone: off
- notice: No words were heard, so nothing was sent. Try again.

## can't be written down

- drops what is heard
- microphone: off
- notice: Couldn’t write that down, so it wasn’t sent. Try again.

## presses the button
## starts hands-free
## ends hands-free
## mutes
## unmutes
## taps yes
## taps no
## taps Stop speaking
## taps Read aloud
## taps Send on what is held
## taps Dismiss
## taps Dismiss all
## opens the settings
## comes back from the settings
## puts the page out of sight
## a turn begins
## a reply comes
## the chat is back
## what is said ends
## what is said fails
## Slop Voice goes deaf
## 2 minutes pass

- nothing

## lets go of the button

- ends what is heard
- microphone: off
- transcribing: yes

## slides off the button

- drops what is heard
- microphone: off
- notice: Discarded. Nothing was sent.

## taps Cancel turn

- cancels turn 10 of 7
- notice: The turn was cancelled.

## types and sends

- sends to 7 (start): “Typed.”
- typed: “”

## goes to another chat

- goes to 9
- chat: 9
- connection to it: connecting
- page says: Now in Slop Factory review.

## leaves the page

- drops what is heard
- hangs up
- chat: opening
- connection to it: none
- microphone: off
- voice: closed

## the chat is archived

- closed to talk: archived

## the chat is out of reach

- connection to it: reconnecting

## the chat is out of reach for 10 s

- drops what is heard
- connection to it: reconnecting
- microphone: off
- notice: What you were saying was dropped. Nothing of it was sent.
- cutOff: yes

## Slop Voice is lost

- hangs up
- microphone: off
- voice: lost
- typed: “”
- notice: The connection was lost before that was written down, so it wasn’t sent. Say it again.
- 1 s later, connects (push_to_talk, recovery)
- 1 s later, voice: opening
