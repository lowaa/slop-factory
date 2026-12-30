# hands-free, answering

## says “Yes”
## says “Send that”
## says “Send it”
## says “Send”, too short to be sure of
## says “Send”, unclear but sure enough for an answer
## says “Yes”, unclear but sure enough for an answer

- sends to 7 (start): “Merge ticket 234.”
- hands-free: on
- question: none

## says “No”
## says “Stop”
## says “Cancel”
## says “Never mind”
## says “Dismiss that”
## says “Dismiss all”
## says “Discard that”
## says “Discard”, too short to be sure of

- hands-free: on
- question: none
- notice: Discarded. Nothing was sent.

## says “Cancel the turn”

- says: “I didn’t catch that. You said: Merge ticket 234. Say “send”, “discard” or the right number. What would you like to do?”
- hands-free: on
- notice: That sounded like “Cancel the turn.”. Say “send”, “discard” or the right number.
- speaking: yes

## says “Start talking”

- says: “I’m not sure what that was. You said: Merge ticket 234. Say “send”, “discard” or the right number. What would you like to do?”
- hands-free: on
- notice: That may have been “Stop”, so it didn’t answer the question. Say “no”, or answer on screen.
- speaking: yes

## says “Delete that”

- says: “I didn’t catch that. You said: Merge ticket 234. Say “send”, “discard” or the right number. What would you like to do?”
- hands-free: on
- notice: That sounded like “Delete that.”. Say “send”, “discard” or the right number.
- speaking: yes

## says “Send”, too unclear

- says: “That wasn’t clear enough to be sure of. You said: Merge ticket 234. Say “send”, “discard” or the right number. What would you like to do?”
- hands-free: on
- notice: That wasn’t clear enough to be sure of, so it didn’t answer the question. Say it again, or answer on screen.
- speaking: yes

## says “Help”, too short to be sure of
## says “What are we stuck on?”

- says: “I’m waiting to hear whether to send a message. You said: Merge ticket 234. That can be hard to undo, so I check that 234 is right. Say “send”, “discard” or the right number.”
- says: “What would you like to do?”
- hands-free: on
- notice: Say “send”, “discard” or the right number.
- speaking: yes

## says “The second one”

- says: “I didn’t catch that. You said: Merge ticket 234. Say “send”, “discard” or the right number. What would you like to do?”
- hands-free: on
- notice: That sounded like “The second one.”. Say “send”, “discard” or the right number.
- speaking: yes

## says “Switch to the planning chat”

- says: “I didn’t catch that. You said: Merge ticket 234. Say “send”, “discard” or the right number. What would you like to do?”
- hands-free: on
- notice: That sounded like “Switch to the planning chat.”. Say “send”, “discard” or the right number.
- speaking: yes

## says “Switch to”

- says: “I didn’t catch that. You said: Merge ticket 234. Say “send”, “discard” or the right number. What would you like to do?”
- hands-free: on
- notice: That sounded like “Switch to”. Say “send”, “discard” or the right number.
- speaking: yes

## says “Switch chats”

- says: “I didn’t catch that. You said: Merge ticket 234. Say “send”, “discard” or the right number. What would you like to do?”
- hands-free: on
- notice: That sounded like “Switch chats.”. Say “send”, “discard” or the right number.
- speaking: yes

## says “More detail”

- says: “I didn’t catch that. You said: Merge ticket 234. Say “send”, “discard” or the right number. What would you like to do?”
- hands-free: on
- notice: That sounded like “More detail.”. Say “send”, “discard” or the right number.
- speaking: yes

## says “Run the tests”

- says: “I didn’t catch that. You said: Merge ticket 234. Say “send”, “discard” or the right number. What would you like to do?”
- hands-free: on
- notice: That sounded like “Run the tests.”. Say “send”, “discard” or the right number.
- speaking: yes

## says “Merge ticket 99”, in doubt

- says: “I didn’t catch that. You said: Merge ticket 234. Say “send”, “discard” or the right number. What would you like to do?”
- hands-free: on
- notice: That sounded like “Merge ticket 99.”. Say “send”, “discard” or the right number.
- speaking: yes

## says “Hm”, too short to be sure of

- hands-free: on
- notice: That was too short to be sure of, so it didn’t answer the question. Say it again, or answer on screen.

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

## taps yes

- sends to 7 (start): “Merge ticket 234.”
- question: none

## taps no

- question: none

## taps Read aloud

- says (reply): “Two findings are left.”
- speaking: yes
- reading: yes

## taps Cancel turn

- cancels turn 10 of 7
- notice: The turn was cancelled.

## types and sends

- typed: “”

## goes to another chat

- goes to 9
- drops what is heard
- says: “Now in Slop Factory review.”
- chat: 9
- connection to it: connecting
- hands-free: on
- microphone: opening
- question: none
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
- question: none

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
- question: doubts “Merge ticket 234.”, on screen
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
