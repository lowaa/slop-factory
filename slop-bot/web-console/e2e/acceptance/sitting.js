// Leads a person through one part of the short sitting, on the real Voice page
// with the phone's own microphone. It shows what was heard, and sends the rig
// what the page did with it. The rig keeps counts only.
/* oxlint-disable no-await-in-loop -- a sitting is one step after another */
/* oxlint-disable consistent-function-scoping -- outside, these would be the page's globals */
(() => {
  const [kind, name] = (sessionStorage.getItem("acceptance") ?? "").split(":");
  if (kind !== "sit" || !location.search.includes("view=voice")) return;

  const pause = ms => new Promise(done => { setTimeout(done, ms); });
  // A phone's network comes and goes, and a step mustn't be lost to that.
  async function post(path, body) {
    for (;;) {
      const response = await fetch(`/acceptance/sitting/${path}`, { method: "POST", body: JSON.stringify(body) }).catch(() => undefined);
      if (response?.ok) return response.json();
      await pause(500);
    }
  }
  const named = b => (b.ariaLabel ?? b.textContent).trim();
  const button = (label, within = document) => [...within.querySelectorAll("button")].find(b => named(b) === label);
  const [waiting, done] = ["#222", "#14532d"];
  // What the page played isn't always what a phone let somebody hear.
  const silent = "I heard nothing";

  const add = (tag, styles) => {
    const made = document.createElement(tag);
    Object.assign(made.style, styles);
    panel.append(made);
    return made;
  };
  const panel = document.createElement("div");
  panel.id = "acceptance";
  Object.assign(panel.style, { flex: "none", padding: "10px", background: waiting, color: "#fff", font: "16px sans-serif", textAlign: "center", overflow: "auto", maxHeight: "45dvh" });
  const small = add("small", { display: "block", opacity: "0.8" });
  const tell = add("p", { margin: "4px 0" });
  const words = add("p", { margin: "4px 0", font: "bold 19px sans-serif" });
  const heard = add("p", { margin: "4px 0", whiteSpace: "pre-line" });
  const row = add("div", { display: "flex", flexWrap: "wrap", gap: "8px", justifyContent: "center" });
  const show = (instruction, sentence = "") => { tell.textContent = instruction; words.textContent = sentence && `“${sentence}”`; };

  function offer(label) {
    const made = document.createElement("button");
    made.textContent = label;
    Object.assign(made.style, { padding: "10px 18px", font: "bold 16px sans-serif" });
    row.append(made);
    return made;
  }
  const tapped = made => new Promise(go => { made.addEventListener("click", () => go(made.textContent), { once: true }); });

  // Over leads somebody to talk over a reply. The step starts that reply itself:
  // one left from the step before is over by the time it is needed.
  class Over {
    #at = "first";
    missed = 0;
    constructor({ first, say, tell: after }) {
      Object.assign(this, { first, say: say[0], after });
      show("Say this, and wait until it talks:", first);
    }

    talks() {
      if (this.#at !== "first") return;
      this.#at = "second";
      show("Now, while it is talking, say:", this.say);
    }

    look() {
      if (this.#at !== "second") return;
      if (document.querySelector(".hands-free__status")?.textContent === "Hearing you") {
        this.#at = "said";
        show(this.after);
      } else if (!button("Stop speaking")) {
        this.#at = "first";
        this.missed++;
        show("It finished before you spoke. Say this again, and wait until it talks:", this.first);
      }
    }

    get did() {
      return { talkedOver: this.#at === "said", missed: this.missed };
    }
  }
  let over;

  // What the page does with what it heard, since the step began.
  let seen;
  const known = new WeakSet();
  const holds = new Set();
  let begun;
  const begin = () => {
    begun = performance.now();
    // audible: when each reply began to be heard, in seconds from here.
    seen = { held: [], questions: [], sends: 0, spoken: 0, audible: [] };
  };
  begin();
  addEventListener("slop-voice-turn", ({ detail }) => {
    if (detail.outcome === "spoken") seen.spoken++;
    if (detail.outcome === "not_spoken") return;
    seen.audible.push(Math.round((performance.now() - begun) / 100) / 10);
    over?.talks();
  });
  addEventListener("click", ({ target }) => {
    const pressed = target.closest?.(".voice-held button");
    if (pressed?.ariaDisabled === "false" && named(pressed).startsWith("Send “")) seen.sends++;
  }, true);
  // Whatever is on screen in one step is new only once.
  function look() {
    for (const held of document.querySelectorAll("[data-words]")) {
      // Shown again once the one after it is gone.
      if (holds.has(held.dataset.words)) continue;
      holds.add(held.dataset.words);
      seen.held.push(held.querySelector("p").textContent.replace(/ Not sent\..*$/, "").replace(/^“|”$/g, ""));
    }
    for (const asked of document.querySelectorAll(".voice-question h2")) {
      if (known.has(asked)) continue;
      known.add(asked);
      seen.questions.push(asked.textContent);
    }
  }
  setInterval(() => { look(); over?.look(); }, 100);
  const chat = () => document.querySelector(".voice-page header strong")?.textContent;

  async function watch({ wait, play, first }, ended) {
    const from = chat();
    while (!ended.aborted) {
      const { sent } = await post("heard", {});
      const lines = [...sent.map(s => `✓ Sent: ${s}`), ...seen.held.map(s => `✋ Not sent: ${s}`), ...seen.questions.map(q => `? It asked: ${q}`)];
      if (seen.audible.length) lines.push("🔊 It has answered.");
      if (chat() !== from) lines.push(`→ Now in: ${chat()}`);
      if (play === undefined && !button("End hands-free")) lines.unshift("The microphone is off. Tap Start hands-free below, then say it again.");
      if (ended.aborted) return;
      heard.textContent = lines.join("\n");
      const did = first ? over.did.talkedOver : lines.length;
      if (!wait) panel.style.background = did ? done : waiting;
      await pause(300);
    }
  }

  async function counted(seconds) {
    for (let left = seconds; left > 0; left--) {
      small.textContent = `${small.dataset.at} · ${left} s`;
      await pause(1000);
    }
    panel.style.background = done;
    show("That’s enough. Tap Next.");
  }

  // Only a tap may make a page play sound, and this passes one on.
  function plays(at) {
    const replies = [...document.querySelectorAll(".voice-messages article[data-role=assistant]")];
    (button("Read again", replies[at]) ?? button("Read aloud", replies[at])).click();
  }

  // What one step left would take the next one's room, or be taken for its reply.
  async function tidy() {
    for (let left; (left = document.querySelector(".voice-held button[aria-label^=Dismiss]")); await pause(50)) left.click();
    const open = document.querySelector(".voice-question") ?? row;
    (button("Cancel", open) ?? button("Discard", open))?.click();
    button("Stop speaking")?.click();
  }

  async function step(part, i, { play, choices, wait, ...rest }) {
    small.dataset.at = `${part.title} · ${i + 1} of ${part.steps.length}`;
    small.textContent = small.dataset.at;
    heard.textContent = "";
    panel.style.background = waiting;
    row.replaceChildren();
    await tidy();
    begin();
    if (rest.first) over = new Over(rest);
    if (!over) show(rest.tell, rest.show ?? rest.say?.[0]);
    await post("begin", {});
    const ended = new AbortController();
    const watching = watch({ wait, play, first: rest.first }, ended.signal);
    if (play !== undefined) {
      const again = offer("Play");
      again.addEventListener("click", () => { plays(play); again.textContent = "Play again"; });
      await tapped(again);
      show("Listen to the end. How did this reply sound? Choose one answer. The same one each time is fine.");
    }
    if (wait) await counted(wait);
    const answers = [...choices ?? ["Next"]];
    if (!wait) answers.push(silent);
    const choice = await Promise.race(answers.map(label => tapped(offer(label))));
    ended.abort();
    await watching;
    const talked = over?.did;
    over = undefined;
    // What is played from the list is no answer to anything.
    const { spoken, audible, ...did } = seen;
    await post("end", { part: name, i, choice: choice === "Next" ? undefined : choice, chat: chat(), ...did, ...talked,
      ...(play === undefined && { spoken, audible }) });
  }

  async function sit() {
    document.body.prepend(panel);
    // The app is as high as the screen, and has to leave the panel its room.
    const room = new CSSStyleSheet();
    room.replaceSync("body { display: flex; flex-direction: column; height: 100dvh } #root { flex: 1; min-height: 0 } #root > * { height: 100% } main > .bar, .voice-page:has(.voice-question) .voice-messages { display: none } .voice-page:has(.voice-question) .voice-controls { max-height: none }");
    document.adoptedStyleSheets.push(room);
    const part = await (await fetch(`/acceptance/sitting/part?name=${name}`)).json();
    small.textContent = part.title;
    const listens = part.steps[0].play !== undefined;
    let chosen = false;
    const ready = () => listens ? chosen && (button("Read aloud") ?? button("Read again")) : button("End hands-free");
    show(listens ? "Tap 1 to begin." : part.before ?? "Tap Start hands-free below. After each sentence wait for its answer, then tap Next.");
    // Doing only some steps again.
    let first = 0;
    for (const i of part.steps.keys()) {
      const number = offer(String(i + 1));
      number.style.padding = "8px 11px";
      number.addEventListener("click", () => {
        [first, chosen] = [i, true];
        heard.textContent = `Starts at step ${i + 1}.`;
      });
    }
    heard.textContent = "To do only some steps again, tap the first one's number.";
    while (!ready()) await pause(100);
    for (const [i, one] of part.steps.entries()) if (i >= first) await step(part, i, one);
    small.textContent = "";
    heard.textContent = "";
    row.replaceChildren();
    panel.style.background = done;
    show("This part is finished. Thank you.");
    if (button("End hands-free")) button("End hands-free").click();
    const back = offer("Back to the list");
    await tapped(back);
    location.assign("/acceptance/");
  }

  // The phone's own processing, as the browser reports it.
  const { mediaDevices } = navigator;
  if (mediaDevices) {
    const ask = mediaDevices.getUserMedia.bind(mediaDevices);
    mediaDevices.getUserMedia = async wanted => {
      const stream = await ask(wanted);
      const { autoGainControl, noiseSuppression, echoCancellation } = stream.getAudioTracks()[0].getSettings();
      void post("microphone", { autoGainControl, noiseSuppression, echoCancellation });
      return stream;
    };
  }
  addEventListener("DOMContentLoaded", () => void sit());
})();
