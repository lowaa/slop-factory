// What people say to a question that they lost track of, or can't see. It only counts
// while the page asks something, so it can be generous: at worst the user hears what
// is asked once more. None of it may be an answer.

const plain = (text: string) => text.toLowerCase().replace(/[’‘]/g, "'").replace(/[^\p{L}\p{N}' ]/gu, " ").replace(/\b(what|where|who|that|it|here|how)'s\b/g, "$1 is")
  .replace(/\b(we|you|they)'re\b/g, "$1 are").replace(/\bi'm\b/g, "i am").replace(/\bi've\b/g, "i have").replace(/\b(can|do|did|does|could|have|was)(?:n't|'t)\b/g, "$1 not").replace(/\bcannot\b/g, "can not")
  .trim().replace(/\s+/g, " ");

const opening = /^(?:(?:um|uh|er|oh|ah|hey|hang on|hold on|wait|wait a (?:minute|second|moment)|sorry|excuse me|ok|okay|so|and|but|well|please|now|slop bot|can you|could you|would you|will you|can i|could i|i said|just) )+/;
const ending = /(?: (?:please|again|then|now|right now|at the moment|here|exactly|for me|to me|one more time|once more|thanks|sorry))+$/;

const it = "(?:it|that|this|that one|this one|the (?:question|message|last (?:bit|part|one|thing)|options|choices|words)|your question|my options|what (?:you|i) (?:just )?said|everything|all of (?:it|that))";
const doing = "(?:stuck|saying|waiting|asking|doing|talking|confirming|deciding|answering|looking|held up|supposed|meant|being asked|up to|at|on|in the middle)";
const who = "(?:i|we|you)";

const calls = [
  // "Help", "I need some help", "can you help me with this".
  `(?:i (?:need|want|could use) |give me |get )?(?:some |a bit of |a little )?help(?: me)?(?: out)?(?: with ${it})?`,
  "(?:i am|we are|am i|are we) (?:stuck|lost|confused|not sure(?: what .+)?|not following)",
  // "What are we stuck on?", "what is it you're waiting for?", "why are you asking me that?", "where are we?".
  `(?:tell me |remind me |explain )?(?:what|where|why|which one|who) (?:is it )?(?:(?:am|are|were|was) )?${who}(?: (?:am|are|were|was))?(?: ${doing}(?: .+)?)?`,
  `(?:what|why) (?:do|did|does|can|could|should|would|must|have) (?:not )?${who}(?: (?:just|even|have to|need to|got to))?(?: (?:say|said|ask|asked|asking|mean|want|need|do|answer|choose|pick|hear|heard|know|tell you|reply|respond|wait|stop))?(?: (?:to|me|from|for|about|with|by))*(?: (?:say|do|know|answer|hear|${it}))?`,
  `(?:how|what) (?:do|can|should|could|must) ${who} (?:answer|say|reply|respond|do|choose|get out of)(?: (?:to |about |with )?${it})?`,
  // "What's the question?", "what was that?", "what is happening?", "what's on the screen?".
  "(?:what|which|where) (?:is|was|were|are) (?:the |my |your |our |all the )?(?:last |current |open )?(?:question|questions|options|option|choices|choice|problem|issue|matter|hold ?up|delay|status|situation|message|command|word|words|answer|answers)(?: about)?",
  "what (?:is|was) (?:it|that|this|that about|this about|it about|that word|going on|happening|up|wrong|next|on (?:the |my )?(?:screen|page|phone)|there|all (?:that|this)(?: about)?|being asked|the (?:question|problem) (?:about|with .+))",
  "(?:what|which) (?:word|words|message|command|question|part)(?: (?:was|is|are|were|did|do) .+)?",
  "what (?:does|did|do) (?:it|that|this|the (?:screen|page)|they) (?:say|mean|ask|want)",
  "what(?: now| next| else| happened| happens (?:now|next)| about it| for)?|why|huh|pardon(?: me)?|excuse me|come again|beg your pardon|i beg your pardon",
  // "Say that again", "repeat that", "read it back", "tell me once more".
  `(?:say|repeat|read|reread|tell me|remind me|explain|ask|ask me|give me|sum|sum up|summari[sz]e|describe|go over|run through|run me through|start over with)(?: ${it})?(?: (?:back|out|out loud|aloud|up|over))*`,
  `(?:say|repeat|read|tell me|ask|ask me) (?:${it} )?(?:again|once more|one more time|another time|slower|slowly|louder)|again|once more|one more time`,
  // "I didn't hear that", "I can't see the screen", "I don't know what to say", "I missed that".
  `i (?:did|do|can|could|have) not (?:\\w+ )?(?:hear|heard|catch|caught|get|got|understand|understood|follow|remember|know|see|look at|read|tell)(?: (?:it|that|this|you|the (?:screen|phone|page|question|message)|my (?:screen|phone)|anything|properly))*(?: (?:what|which|where|why|how) .+)?`,
  "i (?:have )?(?:missed|forgot|forgotten|lost)(?: (?:it|that|this|track|the question|what .+))?",
  "i am (?:driving|walking|cooking|not looking(?: at .+)?|away from (?:the|my) (?:screen|phone|desk|computer)|blind)",
  "are you (?:there|waiting(?: for .+)?|stuck|asking(?: me)?(?: something| a question)?|listening|still there)|is (?:there|that) (?:a|another) question|(?:did|do) you (?:ask|want|need|say) (?:me )?(?:something|anything)",
];

// Whoever says more than this isn't asking for help.
const mostWords = 20;

const call = new RegExp(`^(?:${calls.join("|")})$`);

// asksForHelp reports whether somebody wants to hear what is asked, and what they can say.
export function asksForHelp(text: string) {
  const said = plain(text);
  if (said.split(" ").length > mostWords) return false;
  const bare = said.replace(opening, "");
  return [said, bare, bare.replace(ending, "")].some(words => call.test(words));
}
