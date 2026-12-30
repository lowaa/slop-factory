# hands-free, at work

## says “Yes”

- sends to 7 (join): “Yes.”

## says “No”

- sends to 7 (join): “No.”

## says “Stop”

- notice: The agent is still working. To stop that, say “cancel” or use Cancel turn.

## says “Cancel”
## says “Cancel the turn”

- drops what is heard
- says: “Cancel the turn?”
- microphone: paused
- to cancel: just_began
- speaking: yes

## says “Never mind”

- sends to 7 (join): “Never mind.”

## says “Start talking”

- held: “Start talking.”

## says “Dismiss that”

- sends to 7 (join): “Dismiss that.”

## says “Dismiss all”

- sends to 7 (join): “Dismiss all.”

## says “Discard that”

- sends to 7 (join): “Discard that.”

## says “Discard”, too short to be sure of

- held: “Discard.”

## says “Delete that”

- sends to 7 (join): “Delete that.”

## says “Send that”

- sends to 7 (join): “Send that.”

## says “Send it”

- sends to 7 (join): “Send it.”

## says “Send”, too short to be sure of
## says “Send”, unclear but sure enough for an answer
## says “Send”, too unclear

- held: “Send.”

## says “Yes”, unclear but sure enough for an answer

- says: “You said: Yes. Is that right?”
- question: doubts “Yes.”
- speaking: yes

## says “Help”, too short to be sure of

- held: “Help.”

## says “What are we stuck on?”

- sends to 7 (join): “What are we stuck on?”

## says “The second one”

- sends to 7 (join): “The second one.”

## says “Switch to the planning chat”

- goes to 8
- drops what is heard
- says: “Now in Slop Voice planning.”
- chat: 8
- connection to it: connecting
- microphone: opening
- page says: Now in Slop Voice planning.
- speaking: yes

## says “Switch to”

- 1 s later, notice: “Switch to” sounded unfinished, so nothing was done. Say all of it again.

## says “Switch chats”

- goes to list
- drops what is heard
- says: “Which chat? First, Slop Voice planning. Second, Slop Factory review.”
- microphone: paused
- command: which “Switch chats.”
- speaking: yes

## says “More detail”

- sends to 7 (join): “More detail.”

## says “Run the tests”

- sends to 7 (join): “Run the tests.”

## says “Merge ticket 99”, in doubt

- says: “You said: Merge ticket 99. There is no ticket 99. Is that right?”
- question: doubts “Merge ticket 99.”
- speaking: yes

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
## taps Stop speaking
## taps Send on what is held
## taps Dismiss
## taps Dismiss all
## comes back from the settings
## a turn begins
## the chat is back
## what is said ends
## what is said fails

- nothing

## ends hands-free

- drops what is heard
- hangs up
- connects (push_to_talk, first)
- hands-free: none
- microphone: off
- voice: opening

## mutes

- drops what is heard
- hands-free: muted
- microphone: off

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
- drops what is heard
- says: “Now in Slop Factory review.”
- chat: 9
- connection to it: connecting
- microphone: opening
- page says: Now in Slop Factory review.
- speaking: yes

## opens the settings

- drops what is heard
- microphone: off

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

## a reply comes

- says (reply): “It is fixed.”
- speaking: yes
- reading: yes

## the chat is archived

- drops what is heard
- hangs up
- connects (push_to_talk, first)
- closed to talk: archived
- hands-free: none
- microphone: off
- voice: opening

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

## 2 minutes pass

- says: “Okay, looking into it.”
- speaking: yes
