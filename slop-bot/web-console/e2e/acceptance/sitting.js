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
  const button = (label, within = document) => [...within.querySelectorAll("button")].find(b => b.textContent.trim() === label);
  const [waiting, done] = ["#222", "#14532d"];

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

  // What the page does with what it heard, since the step began.
  let seen;
  const known = new WeakSet();
  const begin = () => { seen = { held: [], questions: [], sends: 0, spoken: 0 }; };
  begin();
  addEventListener("slop-voice-turn", ({ detail }) => { if (detail.outcome === "spoken") seen.spoken++; });
  addEventListener("click", ({ target }) => {
    if (target.closest?.(".voice-held button")?.textContent.trim() === "Send") seen.sends++;
  }, true);
  // Whatever is on screen in one step is new only once.
  function look() {
    for (const held of document.querySelectorAll(".voice-held > div")) {
      if (known.has(held)) continue;
      known.add(held);
      seen.held.push(held.querySelector("p").textContent.replace(/ Not sent\..*$/, "").replace(/^“|”$/g, ""));
    }
    for (const asked of document.querySelectorAll(".voice-question h2")) {
      if (known.has(asked)) continue;
      known.add(asked);
      seen.questions.push(asked.textContent);
    }
  }
  setInterval(look, 100);
  const chat = () => document.querySelector(".voice-page header strong")?.textContent;

  async function watch({ wait, play }, over) {
    const from = chat();
    while (!over.aborted) {
      const { sent } = await post("heard", {});
      const lines = [...sent.map(s => `✓ Sent: ${s}`), ...seen.held.map(s => `✋ Not sent: ${s}`), ...seen.questions.map(q => `? It asked: ${q}`)];
      if (seen.spoken) lines.push("🔊 It has answered.");
      if (chat() !== from) lines.push(`→ Now in: ${chat()}`);
      if (play === undefined && !button("End hands-free")) lines.unshift("The microphone is off. Tap Start hands-free below, then say it again.");
      if (over.aborted) return;
      heard.textContent = lines.join("\n");
      if (!wait) panel.style.background = lines.length ? done : waiting;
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

  async function step(part, i, { play, choices, wait, ...rest }) {
    small.dataset.at = `${part.title} · ${i + 1} of ${part.steps.length}`;
    small.textContent = small.dataset.at;
    show(rest.tell, rest.show ?? rest.say?.[0]);
    heard.textContent = "";
    panel.style.background = waiting;
    row.replaceChildren();
    // What one step left on screen would take the next one's room.
    for (const left of document.querySelectorAll(".voice-held button")) if (left.textContent.trim() === "Dismiss") left.click();
    const open = document.querySelector(".voice-question") ?? row;
    (button("Cancel", open) ?? button("Discard", open))?.click();
    begin();
    await post("begin", {});
    const over = new AbortController();
    const watching = watch({ wait, play }, over.signal);
    if (play !== undefined) {
      const again = offer("Play");
      again.addEventListener("click", () => { plays(play); again.textContent = "Play again"; });
      await tapped(again);
    }
    if (wait) await counted(wait);
    const choice = await Promise.race((choices ?? ["Next"]).map(label => tapped(offer(label))));
    over.abort();
    await watching;
    // What is played from the list is no answer to anything.
    const { spoken, ...did } = seen;
    await post("end", { part: name, i, choice: choices && choice, chat: chat(), ...did, spoken: play === undefined ? spoken : undefined });
  }

  async function sit() {
    document.body.prepend(panel);
    // The app is as high as the screen, and has to leave the panel its room.
    const room = new CSSStyleSheet();
    room.replaceSync("body { display: flex; flex-direction: column; height: 100dvh } #root { flex: 1; min-height: 0 } #root > * { height: 100% } main > .bar, .voice-page:has(.voice-question) .voice-messages { display: none } .voice-page:has(.voice-question) .voice-controls { max-height: none }");
    document.adoptedStyleSheets.push(room);
    const part = await (await fetch(`/acceptance/sitting/part?name=${name}`)).json();
    small.textContent = part.title;
    const ready = part.steps[0].play === undefined ? () => button("End hands-free") : () => button("Read aloud") ?? button("Read again");
    show(part.steps[0].play === undefined ? part.before ?? "Tap Start hands-free below. After each sentence wait for its answer, then tap Next." : "One moment…");
    while (!ready()) await pause(100);
    for (const [i, one] of part.steps.entries()) await step(part, i, one);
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
