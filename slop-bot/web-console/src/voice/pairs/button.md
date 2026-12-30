# button

## says “Yes”

- sends to 7 (start): “Yes.”
- ends what is heard

## says “No”

- sends to 7 (start): “No.”
- ends what is heard

## says “Stop”
## says “Cancel”

- ends what is heard
- notice: Nothing was sent.

## says “Cancel the turn”

- ends what is heard
- notice: The agent wasn’t working on anything, so nothing was cancelled.

## says “Never mind”

- sends to 7 (start): “Never mind.”
- ends what is heard

## says “Start talking”

- sends to 7 (start): “Start talking.”
- ends what is heard

## says “Dismiss that”

- sends to 7 (start): “Dismiss that.”
- ends what is heard

## says “Dismiss all”

- sends to 7 (start): “Dismiss all.”
- ends what is heard

## says “Discard that”

- sends to 7 (start): “Discard that.”
- ends what is heard

## says “Discard”, too short to be sure of

- ends what is heard
- says: “You said: Discard. Is that right?”
- question: doubts “Discard.”
- speaking: yes

## says “Delete that”

- sends to 7 (start): “Delete that.”
- ends what is heard

## says “Send that”

- sends to 7 (start): “Send that.”
- ends what is heard

## says “Send it”

- sends to 7 (start): “Send it.”
- ends what is heard

## says “Send”, too short to be sure of
## says “Send”, unclear but sure enough for an answer
## says “Send”, too unclear

- ends what is heard
- says: “You said: Send. Is that right?”
- question: doubts “Send.”
- speaking: yes

## says “Yes”, unclear but sure enough for an answer

- ends what is heard
- says: “You said: Yes. Is that right?”
- question: doubts “Yes.”
- speaking: yes

## says “Help”, too short to be sure of

- ends what is heard
- says: “You said: Help. Is that right?”
- question: doubts “Help.”
- speaking: yes

## says “What are we stuck on?”

- sends to 7 (start): “What are we stuck on?”
- ends what is heard

## says “The second one”

- sends to 7 (start): “The second one.”
- ends what is heard

## says “Switch to the planning chat”

- goes to 8
- ends what is heard
- says: “Now in Slop Voice planning.”
- chat: 8
- connection to it: connecting
- page says: Now in Slop Voice planning.
- speaking: yes

## says “Switch to”

- sends to 7 (start): “Switch to”
- ends what is heard

## says “Switch chats”

- goes to list
- ends what is heard

## says “More detail”

- sends to 7 (start): “More detail.”
- ends what is heard

## says “Run the tests”

- sends to 7 (start): “Run the tests.”
- ends what is heard

## says “Merge ticket 99”, in doubt

- ends what is heard
- says: “You said: Merge ticket 99. There is no ticket 99. Is that right?”
- question: doubts “Merge ticket 99.”
- speaking: yes

## says “Hm”, too short to be sure of

- ends what is heard
- says: “You said: Hm. Is that right?”
- question: doubts “Hm.”
- speaking: yes

## makes a sound with no words

- ends what is heard
- notice: No words were heard, so nothing was sent. Try again.

## can't be written down

- notice: Couldn’t write that down, so it wasn’t sent. Try again.

## presses the button

- microphone: opening

## lets go of the button
## slides off the button
## ends hands-free
## mutes
## unmutes
## taps yes
## taps no
## taps Stop speaking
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

## starts hands-free

- hangs up
- connects (hands_free, first)
- hands-free: on
- microphone: opening
- voice: opening

## taps Read aloud

- says (reply): “Two findings are left.”
- speaking: yes
- reading: yes

## taps Cancel turn

- cancels turn 10 of 7
- notice: The turn was cancelled.

## types and sends

- sends to 7 (start): “Typed.”
- typed: “”

## goes to another chat

- goes to 9
- says: “Now in Slop Factory review.”
- chat: 9
- connection to it: connecting
- page says: Now in Slop Factory review.
- speaking: yes

## leaves the page

- hangs up
- chat: opening
- connection to it: none
- voice: closed

## the chat is archived

- closed to talk: archived

## the chat is out of reach

- connection to it: reconnecting

## the chat is out of reach for 10 s

- connection to it: reconnecting
- cutOff: yes

## Slop Voice is lost

- hangs up
- voice: lost
- typed: “”
- 1 s later, connects (push_to_talk, recovery)
- 1 s later, voice: opening
