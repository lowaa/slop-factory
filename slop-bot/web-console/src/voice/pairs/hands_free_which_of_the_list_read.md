# hands-free, which of the list read

## says “Yes”
## says “No”
## says “Cancel the turn”
## says “Never mind”
## says “Start talking”
## says “Dismiss that”
## says “Dismiss all”
## says “Discard that”
## says “Discard”, too short to be sure of
## says “Delete that”
## says “Send that”
## says “Send it”
## says “Send”, too short to be sure of
## says “Send”, unclear but sure enough for an answer
## says “Yes”, unclear but sure enough for an answer
## says “Send”, too unclear
## says “Help”, too short to be sure of
## says “What are we stuck on?”
## says “The second one”
## says “Switch to the planning chat”
## says “Switch to”
## says “Switch chats”
## says “More detail”
## says “Run the tests”
## says “Merge ticket 99”, in doubt
## says “Hm”, too short to be sure of

- stops what is said
- says: “Which chat? First, Slop Voice planning. Second, Slop Factory review.”
- drops what is heard
- microphone: paused
- notice: Only “stop” or “cancel” counts while a question is read. Answer once it has been.

## says “Stop”
## says “Cancel”
## taps no

- goes to chat
- stops what is said
- command: none
- speaking: none

## makes a sound with no words

- stops what is said
- says: “Which chat? First, Slop Voice planning. Second, Slop Factory review.”
- drops what is heard
- microphone: paused

## can't be written down
## presses the button
## lets go of the button
## slides off the button
## starts hands-free
## unmutes
## taps Send on what is held
## taps Dismiss
## taps Dismiss all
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
- command: none
- speaking: none

## mutes

- drops what is heard
- hands-free: muted
- microphone: off

## taps yes

- goes to 8
- stops what is said
- drops what is heard
- says: “Now in Slop Voice planning.”
- chat: 8
- connection to it: connecting
- microphone: opening
- command: none
- page says: Now in Slop Voice planning.

## taps Stop speaking

- stops what is said
- speaking: none

## taps Read aloud

- stops what is said
- says (reply): “Two findings are left.”
- reading: yes
- 1 s later, drops what is heard
- 1 s later, microphone: paused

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
- command: none
- page says: Now in Slop Factory review.

## opens the settings

- stops what is said
- drops what is heard
- microphone: off
- command: none
- speaking: none

## comes back from the settings

- stops what is said
- command: none
- speaking: none

## leaves the page

- drops what is heard
- stops what is said
- hangs up
- chat: opening
- connection to it: none
- hands-free: none
- microphone: off
- voice: closed
- command: none
- speaking: none

## puts the page out of sight

- drops what is heard
- stops what is said
- hangs up
- connects (push_to_talk, first)
- hands-free: none
- microphone: off
- voice: opening
- command: none
- notice: Hands-free ended, as this page was out of sight. Start it again to go on.
- speaking: none

## the chat is archived

- drops what is heard
- stops what is said
- hangs up
- connects (push_to_talk, first)
- closed to talk: archived
- hands-free: none
- microphone: off
- voice: opening
- command: none
- speaking: none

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
- command: none
- notice: Hands-free ended, as Slop-bot can’t be reached. Start it again once it is back.
- cutOff: yes
- speaking: none

## what is said ends
## what is said fails

- speaking: none

## Slop Voice is lost

- hangs up
- sounds that nobody listens
- hands-free: none
- microphone: off
- voice: lost
- command: none
- typed: “”
- speaking: none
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
- command: none
- notice: Slop Voice can’t tell when you speak right now, so hands-free ended. You can still hold the button to talk.
- speaking: none
