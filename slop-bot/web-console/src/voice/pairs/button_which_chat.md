# button, which chat

## says “Yes”

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “Yes.”. Say its name, or “the first one”.
- speaking: yes

## says “No”
## says “Stop”
## says “Cancel”
## says “Never mind”

- ends what is heard
- command: none

## says “Cancel the turn”

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “Cancel the turn.”. Say its name, or “the first one”.
- speaking: yes

## says “Start talking”

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “Start talking.”. Say its name, or “the first one”.
- speaking: yes

## says “Dismiss that”

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “Dismiss that.”. Say its name, or “the first one”.
- speaking: yes

## says “Dismiss all”

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “Dismiss all.”. Say its name, or “the first one”.
- speaking: yes

## says “Delete that”

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “Delete that.”. Say its name, or “the first one”.
- speaking: yes

## says “Send that”

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “Send that.”. Say its name, or “the first one”.
- speaking: yes

## says “Send it”

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “Send it.”. Say its name, or “the first one”.
- speaking: yes

## says “The second one”

- goes to 9
- ends what is heard
- says: “Now in Slop Factory review.”
- chat: 9
- connection to it: connecting
- command: none
- page says: Now in Slop Factory review.
- speaking: yes

## says “Switch to the planning chat”

- goes to 8
- ends what is heard
- says: “Now in Slop Voice planning.”
- chat: 8
- connection to it: connecting
- command: none
- page says: Now in Slop Voice planning.
- speaking: yes

## says “Switch to”

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “Switch to”. Say its name, or “the first one”.
- speaking: yes

## says “Switch chats”

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “Switch chats.”. Say its name, or “the first one”.
- speaking: yes

## says “More detail”

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “More detail.”. Say its name, or “the first one”.
- speaking: yes

## says “Run the tests”

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “Run the tests.”. Say its name, or “the first one”.
- speaking: yes

## says “Merge ticket 99”, in doubt

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “Merge ticket 99.”. Say its name, or “the first one”.
- speaking: yes

## says “Hm”, too short to be sure of

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: That sounded like “Hm.”. Say its name, or “the first one”.
- speaking: yes

## makes a sound with no words

- ends what is heard
- says: “I didn’t catch that. Which conversation? Say “the first one”, or its name.”
- notice: No words were heard. Say its name, or “the first one”.
- speaking: yes

## can't be written down

- notice: Couldn’t write that down, so it wasn’t sent. Try again.

## presses the button

- microphone: opening

## lets go of the button
## slides off the button
## starts hands-free
## ends hands-free
## mutes
## unmutes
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

## taps yes

- goes to 8
- says: “Now in Slop Voice planning.”
- chat: 8
- connection to it: connecting
- command: none
- page says: Now in Slop Voice planning.
- speaking: yes

## taps no

- command: none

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
- command: none
- page says: Now in Slop Factory review.
- speaking: yes

## leaves the page

- hangs up
- chat: opening
- connection to it: none
- voice: closed
- command: none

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
- command: which “Open the slop chat.”, on screen
- typed: “”
- 1 s later, connects (push_to_talk, recovery)
- 1 s later, voice: opening
