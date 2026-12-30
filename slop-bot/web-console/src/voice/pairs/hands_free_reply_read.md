# hands-free, reply read

## says “Yes”

- sends to 7 (start): “Yes.”

## says “No”

- sends to 7 (start): “No.”

## says “Stop”
## says “Cancel”

- stops what is said
- notice: Nothing was sent.
- speaking: none
- reading: none

## says “Cancel the turn”

- stops what is said
- notice: The agent wasn’t working on anything, so nothing was cancelled.
- speaking: none
- reading: none

## says “Never mind”

- sends to 7 (start): “Never mind.”

## says “Start talking”

- stops what is said
- held: “Start talking.”
- speaking: none
- reading: none

## says “Dismiss that”

- sends to 7 (start): “Dismiss that.”

## says “Dismiss all”

- sends to 7 (start): “Dismiss all.”

## says “Discard that”

- sends to 7 (start): “Discard that.”

## says “Discard”, too short to be sure of

- held: “Discard.”

## says “Delete that”

- sends to 7 (start): “Delete that.”

## says “Send that”

- sends to 7 (start): “Send that.”

## says “Send it”

- sends to 7 (start): “Send it.”

## says “Send”, too short to be sure of
## says “Send”, unclear but sure enough for an answer
## says “Send”, too unclear

- held: “Send.”

## says “Yes”, unclear but sure enough for an answer

- says: “You said: Yes. Is that right?”
- question: doubts “Yes.”

## says “Help”, too short to be sure of

- held: “Help.”

## says “What are we stuck on?”

- sends to 7 (start): “What are we stuck on?”

## says “The second one”

- sends to 7 (start): “The second one.”

## says “Switch to the planning chat”

- goes to 8
- stops what is said
- drops what is heard
- says: “Now in Slop Voice planning.”
- chat: 8
- connection to it: connecting
- microphone: opening
- page says: Now in Slop Voice planning.
- reading: none

## says “Switch to”

- 1 s later, notice: “Switch to” sounded unfinished, so nothing was done. Say all of it again.

## says “Switch chats”

- goes to list
- drops what is heard
- says: “Which chat? First, Slop Voice planning. Second, Slop Factory review.”
- microphone: paused
- command: which “Switch chats.”

## says “More detail”

- stops what is said
- says (reply): “It is fixed.”

## says “Run the tests”

- sends to 7 (start): “Run the tests.”

## says “Merge ticket 99”, in doubt

- says: “You said: Merge ticket 99. There is no ticket 99. Is that right?”
- question: doubts “Merge ticket 99.”

## says “Hm”, too short to be sure of

- held: “Hm.”

## makes a sound with no words
## can't be written down
## presses the button
## lets go of the button
## slides off the button
## starts hands-free
## unmutes
## taps yes
## taps no
## taps Send on what is held
## taps Dismiss
## taps Dismiss all
## comes back from the settings
## a turn begins
## a reply comes
## the chat is back
## 2 minutes pass

- nothing

## ends hands-free

- drops what is heard
- stops what is said
- hangs up
- connects (push_to_talk, first)
- hands-free: none
- microphone: off
- voice: opening
- speaking: none
- reading: none

## mutes

- drops what is heard
- hands-free: muted
- microphone: off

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
- drops what is heard
- says: “Now in Slop Factory review.”
- chat: 9
- connection to it: connecting
- microphone: opening
- page says: Now in Slop Factory review.
- reading: none

## opens the settings

- drops what is heard
- microphone: off

## leaves the page

- drops what is heard
- stops what is said
- hangs up
- chat: opening
- connection to it: none
- hands-free: none
- microphone: off
- voice: closed
- speaking: none
- reading: none

## puts the page out of sight

- drops what is heard
- stops what is said
- hangs up
- connects (push_to_talk, first)
- hands-free: none
- microphone: off
- voice: opening
- notice: Hands-free ended, as this page was out of sight. Start it again to go on.
- speaking: none
- reading: none

## the chat is archived

- drops what is heard
- stops what is said
- hangs up
- connects (push_to_talk, first)
- closed to talk: archived
- hands-free: none
- microphone: off
- voice: opening
- speaking: none
- reading: none

## the chat is out of reach

- connection to it: reconnecting

## the chat is out of reach for 10 s

- drops what is heard
- stops what is said
- hangs up
- connects (push_to_talk, first)
- sounds that nobody listens
- connection to it: reconnecting
- hands-free: none
- microphone: off
- voice: opening
- notice: Hands-free ended, as Slop-bot can’t be reached. Start it again once it is back.
- cutOff: yes
- speaking: none
- reading: none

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
- sounds that nobody listens
- hands-free: none
- microphone: off
- voice: lost
- typed: “”
- not read out: 11
- notice: Couldn’t read the reply aloud. It’s on screen.
- speaking: none
- reading: none
- 1 s later, connects (push_to_talk, recovery)
- 1 s later, voice: opening

## Slop Voice goes deaf

- drops what is heard
- stops what is said
- hangs up
- connects (push_to_talk, first)
- hands-free: none
- microphone: off
- voice: opening
- notice: Slop Voice can’t tell when you speak right now, so hands-free ended. You can still hold the button to talk.
- speaking: none
- reading: none
