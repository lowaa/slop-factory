# button, at work

## says “Yes”

- sends to 7 (queue): “Yes.”
- ends what is heard

## says “No”

- sends to 7 (queue): “No.”
- ends what is heard

## says “Stop”

- ends what is heard
- notice: The agent is still working. To stop that, say “cancel” or use Cancel turn.

## says “Cancel”
## says “Cancel the turn”

- ends what is heard
- says: “Cancel the turn?”
- to cancel: just_began
- speaking: yes

## says “Never mind”

- sends to 7 (queue): “Never mind.”
- ends what is heard

## says “Start talking”

- sends to 7 (queue): “Start talking.”
- ends what is heard

## says “Dismiss that”

- sends to 7 (queue): “Dismiss that.”
- ends what is heard

## says “Dismiss all”

- sends to 7 (queue): “Dismiss all.”
- ends what is heard

## says “Discard that”

- sends to 7 (queue): “Discard that.”
- ends what is heard

## says “Discard”, too short to be sure of

- ends what is heard
- says: “You said: Discard. Is that right?”
- question: doubts “Discard.”
- speaking: yes

## says “Delete that”

- sends to 7 (queue): “Delete that.”
- ends what is heard

## says “Send that”

- sends to 7 (queue): “Send that.”
- ends what is heard

## says “Send it”

- sends to 7 (queue): “Send it.”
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

- sends to 7 (queue): “What are we stuck on?”
- ends what is heard

## says “The second one”

- sends to 7 (queue): “The second one.”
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

- sends to 7 (queue): “Switch to”
- ends what is heard

## says “Switch chats”

- goes to list
- ends what is heard

## says “More detail”

- sends to 7 (queue): “More detail.”
- ends what is heard

## says “Run the tests”

- sends to 7 (queue): “Run the tests.”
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
## the chat is back
## what is said ends
## what is said fails
## Slop Voice goes deaf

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

- sends to 7 (queue): “Typed.”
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

## a reply comes

- says (reply): “It is fixed.”
- speaking: yes
- reading: yes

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

## 2 minutes pass

- says: “Okay, looking into it.”
- speaking: yes
