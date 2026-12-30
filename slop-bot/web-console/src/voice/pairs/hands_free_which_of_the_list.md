# hands-free, which of the list

## says “Yes”
## says “Yes”, unclear but sure enough for an answer

- says: “I heard “Yes”. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?”
- notice: That sounded like “Yes.”. Say its name, “the first one” or “cancel”.
- speaking: yes

## says “No”
## says “Stop”
## says “Cancel”
## says “Never mind”
## says “Dismiss that”
## says “Dismiss all”
## says “Discard that”
## says “Discard”, too short to be sure of
## taps no

- goes to chat
- command: none

## says “Cancel the turn”

- says: “I didn’t catch that. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?”
- notice: That sounded like “Cancel the turn.”. Say its name, “the first one” or “cancel”.
- speaking: yes

## says “Start talking”

- says: “I’m not sure what that was. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?”
- notice: That may have been “Stop”, so it didn’t answer the question. Say “no”, or answer on screen.
- speaking: yes

## says “Delete that”

- says: “I heard “Delete that”. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?”
- notice: That sounded like “Delete that.”. Say its name, “the first one” or “cancel”.
- speaking: yes

## says “Send that”

- says: “I heard “Send that”. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?”
- notice: That sounded like “Send that.”. Say its name, “the first one” or “cancel”.
- speaking: yes

## says “Send it”

- says: “I heard “Send it”. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?”
- notice: That sounded like “Send it.”. Say its name, “the first one” or “cancel”.
- speaking: yes

## says “Send”, too short to be sure of
## says “Send”, unclear but sure enough for an answer
## says “Send”, too unclear

- says: “That was too short to be sure of. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?”
- notice: That was too short to be sure of, so it didn’t answer the question. Say it again, or answer on screen.
- speaking: yes

## says “Help”, too short to be sure of
## says “What are we stuck on?”

- says: “I’m waiting to hear which conversation to go to. You said: Switch chats. First, Slop Voice planning. Second, Slop Factory review. Say its name, “the first one” or “leave it”.”
- says: “What would you like to do?”
- notice: Say its name, “the first one” or “cancel”.
- speaking: yes

## says “The second one”
## goes to another chat

- goes to 9
- drops what is heard
- says: “Now in Slop Factory review.”
- chat: 9
- connection to it: connecting
- microphone: opening
- command: none
- page says: Now in Slop Factory review.
- speaking: yes

## says “Switch to the planning chat”
## taps yes

- goes to 8
- drops what is heard
- says: “Now in Slop Voice planning.”
- chat: 8
- connection to it: connecting
- microphone: opening
- command: none
- page says: Now in Slop Voice planning.
- speaking: yes

## says “Switch to”

- says: “I heard “Switch to”. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?”
- notice: That sounded like “Switch to”. Say its name, “the first one” or “cancel”.
- speaking: yes

## says “Switch chats”

- says: “I heard “Switch chats”. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?”
- notice: That sounded like “Switch chats.”. Say its name, “the first one” or “cancel”.
- speaking: yes

## says “More detail”

- says: “I heard “More detail”. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?”
- notice: That sounded like “More detail.”. Say its name, “the first one” or “cancel”.
- speaking: yes

## says “Run the tests”

- says: “I heard “Run the tests”. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?”
- notice: That sounded like “Run the tests.”. Say its name, “the first one” or “cancel”.
- speaking: yes

## says “Merge ticket 99”, in doubt

- says: “I heard “Merge ticket 99”. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?”
- notice: That sounded like “Merge ticket 99.”. Say its name, “the first one” or “cancel”.
- speaking: yes

## says “Hm”, too short to be sure of

- notice: That was too short to be sure of, so it didn’t answer the question. Say it again, or answer on screen.

## makes a sound with no words
## can't be written down
## presses the button
## lets go of the button
## slides off the button
## starts hands-free
## unmutes
## taps Stop speaking
## taps Send on what is held
## taps Dismiss
## taps Dismiss all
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
- command: none

## mutes

- drops what is heard
- hands-free: muted
- microphone: off

## taps Read aloud

- says (reply): “Two findings are left.”
- drops what is heard
- microphone: paused
- speaking: yes
- reading: yes

## taps Cancel turn

- cancels turn 10 of 7
- notice: The turn was cancelled.

## types and sends

- sends to 7 (start): “Typed.”
- typed: “”

## opens the settings

- drops what is heard
- microphone: off
- command: none

## comes back from the settings

- command: none

## leaves the page

- drops what is heard
- hangs up
- chat: opening
- connection to it: none
- hands-free: none
- microphone: off
- voice: closed
- command: none

## puts the page out of sight

- drops what is heard
- hangs up
- connects (push_to_talk, first)
- hands-free: none
- microphone: off
- voice: opening
- command: none
- notice: Hands-free ended, as this page was out of sight. Start it again to go on.

## the chat is archived

- drops what is heard
- hangs up
- connects (push_to_talk, first)
- closed to talk: archived
- hands-free: none
- microphone: off
- voice: opening
- command: none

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
- command: none
- notice: Hands-free ended, as Slop-bot can’t be reached. Start it again once it is back.
- cutOff: yes

## Slop Voice is lost

- hangs up
- sounds that nobody listens
- hands-free: none
- microphone: off
- voice: lost
- command: none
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
- command: none
- notice: Slop Voice can’t tell when you speak right now, so hands-free ended. You can still hold the button to talk.
