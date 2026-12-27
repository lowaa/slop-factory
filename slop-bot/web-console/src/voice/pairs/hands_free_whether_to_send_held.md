# hands-free, whether to send held

## says “Yes”
## says “Send that”
## taps yes
## taps Send on what is held

- sends to 7 (start): “Then.”
- command: none
- held: none

## says “No”
## says “Stop”
## says “Cancel”
## says “Never mind”
## says “Dismiss that”
## says “Dismiss all”
## says “Delete that”
## taps no

- says: “Cleared.”
- command: none
- held: none
- not sent: “Then.”
- page says: Cleared.
- speaking: yes

## says “Cancel the turn”

- says: “I didn’t catch that. Send it?”
- notice: That sounded like “Cancel the turn.”. Say “yes” or “no”.
- speaking: yes

## says “Start talking”

- notice: That may have been “Stop”, so it didn’t answer the question. Say “no”, or answer on screen.

## says “Send it”

- notice: That may have been this page’s own words, so it didn’t count. Say “yes” to agree, or answer on screen.

## says “The second one”

- says: “I didn’t catch that. Send it?”
- notice: That sounded like “The second one.”. Say “yes” or “no”.
- speaking: yes

## says “Switch to the planning chat”

- says: “I didn’t catch that. Send it?”
- notice: That sounded like “Switch to the planning chat.”. Say “yes” or “no”.
- speaking: yes

## says “Switch to”

- says: “I didn’t catch that. Send it?”
- notice: That sounded like “Switch to”. Say “yes” or “no”.
- speaking: yes

## says “Switch chats”

- says: “I didn’t catch that. Send it?”
- notice: That sounded like “Switch chats.”. Say “yes” or “no”.
- speaking: yes

## says “More detail”

- says: “I didn’t catch that. Send it?”
- notice: That sounded like “More detail.”. Say “yes” or “no”.
- speaking: yes

## says “Run the tests”

- says: “I didn’t catch that. Send it?”
- notice: That sounded like “Run the tests.”. Say “yes” or “no”.
- speaking: yes

## says “Merge ticket 99”, in doubt

- says: “I didn’t catch that. Send it?”
- notice: That sounded like “Merge ticket 99.”. Say “yes” or “no”.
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

## taps Dismiss
## taps Dismiss all

- command: none
- held: none
- not sent: “Then.”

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
- microphone: opening
- command: none
- held: none
- not sent: “Then.”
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
- command: none
- held: none
- not sent: “Then.”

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
- command: held “Then.”, on screen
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
