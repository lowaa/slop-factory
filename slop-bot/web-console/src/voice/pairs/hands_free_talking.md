# hands-free, talking

## says “Yes”

- sends to 7 (start): “Yes.”
- hands-free: on

## says “No”

- sends to 7 (start): “No.”
- hands-free: on

## says “Stop”
## says “Cancel”

- hands-free: on
- notice: Nothing was sent.

## says “Cancel the turn”

- hands-free: on
- notice: The agent wasn’t working on anything, so nothing was cancelled.

## says “Never mind”

- sends to 7 (start): “Never mind.”
- hands-free: on

## says “Start talking”

- hands-free: on
- held: “Start talking.”

## says “Dismiss that”

- sends to 7 (start): “Dismiss that.”
- hands-free: on

## says “Dismiss all”

- sends to 7 (start): “Dismiss all.”
- hands-free: on

## says “Discard that”

- sends to 7 (start): “Discard that.”
- hands-free: on

## says “Discard”, too short to be sure of

- hands-free: on
- held: “Discard.”

## says “Delete that”

- sends to 7 (start): “Delete that.”
- hands-free: on

## says “Send that”

- sends to 7 (start): “Send that.”
- hands-free: on

## says “Send it”

- sends to 7 (start): “Send it.”
- hands-free: on

## says “Send”, too short to be sure of
## says “Send”, unclear but sure enough for an answer
## says “Send”, too unclear

- hands-free: on
- held: “Send.”

## says “Yes”, unclear but sure enough for an answer

- says: “You said: Yes. Is that right?”
- hands-free: on
- question: doubts “Yes.”
- speaking: yes

## says “Help”, too short to be sure of

- hands-free: on
- held: “Help.”

## says “What are we stuck on?”

- sends to 7 (start): “What are we stuck on?”
- hands-free: on

## says “The second one”

- sends to 7 (start): “The second one.”
- hands-free: on

## says “Switch to the planning chat”

- goes to 8
- drops what is heard
- says: “Now in Slop Voice planning.”
- chat: 8
- connection to it: connecting
- hands-free: on
- microphone: opening
- page says: Now in Slop Voice planning.
- speaking: yes

## says “Switch to”

- hands-free: on
- 1 s later, notice: “Switch to” sounded unfinished, so nothing was done. Say all of it again.

## says “Switch chats”

- goes to list
- drops what is heard
- says: “Which chat? First, Slop Voice planning. Second, Slop Factory review.”
- hands-free: on
- microphone: paused
- command: which “Switch chats.”
- speaking: yes

## says “More detail”

- sends to 7 (start): “More detail.”
- hands-free: on

## says “Run the tests”

- sends to 7 (start): “Run the tests.”
- hands-free: on

## says “Merge ticket 99”, in doubt

- says: “You said: Merge ticket 99. There is no ticket 99. Is that right?”
- hands-free: on
- question: doubts “Merge ticket 99.”
- speaking: yes

## says “Hm”, too short to be sure of

- hands-free: on
- held: “Hm.”

## makes a sound with no words

- hands-free: on

## can't be written down

- hands-free: on
- notice: Couldn’t write that down, so it wasn’t sent. Try again.

## presses the button
## lets go of the button
## slides off the button
## starts hands-free
## unmutes
## taps yes
## taps no
## taps Stop speaking
## taps Send on what is held
## taps Dismiss
## taps Dismiss all
## comes back from the settings
## a turn begins
## a reply comes
## the chat is back
## what is said ends
## what is said fails
## 2 minutes pass

- nothing

## ends hands-free

- drops what is heard
- hangs up
- connects (push_to_talk, first)
- hands-free: none
- microphone: off
- voice: opening
- notice: What you were saying was dropped. Nothing of it was sent.

## mutes

- drops what is heard
- hands-free: muted
- microphone: off
- notice: What you were saying was dropped. Nothing of it was sent.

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
- drops what is heard
- says: “Now in Slop Factory review.”
- chat: 9
- connection to it: connecting
- hands-free: on
- microphone: opening
- notice: What you were saying was dropped. Nothing of it was sent.
- page says: Now in Slop Factory review.
- speaking: yes

## opens the settings

- drops what is heard
- hands-free: on
- microphone: off
- notice: What you were saying was dropped. Nothing of it was sent.

## leaves the page

- drops what is heard
- hangs up
- chat: opening
- connection to it: none
- hands-free: none
- microphone: off
- voice: closed

## puts the page out of sight

- drops what is heard
- hangs up
- connects (push_to_talk, first)
- hands-free: none
- microphone: off
- voice: opening
- notice: Hands-free ended, as this page was out of sight. Start it again to go on.

## the chat is archived

- drops what is heard
- hangs up
- connects (push_to_talk, first)
- closed to talk: archived
- hands-free: none
- microphone: off
- voice: opening
- notice: What you were saying was dropped. Nothing of it was sent.

## the chat is out of reach

- connection to it: reconnecting

## the chat is out of reach for 10 s

- drops what is heard
- hangs up
- connects (push_to_talk, first)
- sounds that nobody listens
- connection to it: reconnecting
- hands-free: none
- microphone: off
- voice: opening
- notice: Hands-free ended, as Slop-bot can’t be reached. Start it again once it is back.
- cutOff: yes

## Slop Voice is lost

- hangs up
- sounds that nobody listens
- hands-free: none
- microphone: off
- voice: lost
- typed: “”
- notice: The connection was lost before that was written down, so it wasn’t sent. Say it again.
- 1 s later, connects (push_to_talk, recovery)
- 1 s later, voice: opening

## Slop Voice goes deaf

- drops what is heard
- hangs up
- connects (push_to_talk, first)
- hands-free: none
- microphone: off
- voice: opening
- notice: Slop Voice can’t tell when you speak right now, so hands-free ended. You can still hold the button to talk.
