// Runs inside the real Voice page, before its own scripts, and only when the
// rig asked for a run. It talks in place of the microphone, listens to what the
// page plays, and sends the rig times and counts, never words.
/* oxlint-disable no-await-in-loop -- a run is one thing after another */
/* oxlint-disable consistent-function-scoping -- outside, these would be the page's globals */
(() => {
  const run = new URLSearchParams(location.search).get("run");
  if (run) sessionStorage.setItem("acceptance", run);
  const mode = sessionStorage.getItem("acceptance");
  // off is kept too, so that it outlasts a reload after another run.
  if (!mode || mode === "off" || mode.startsWith("sit:") || !location.search.includes("view=voice")) return;

  const [kind, count, nth] = mode.split(":");
  const pause = ms => new Promise(done => { setTimeout(done, ms); });
  const post = (path, body) => fetch(`/acceptance/${path}`, { method: "POST", body: JSON.stringify(body) }).then(r => r.json());
  const button = name => [...document.querySelectorAll("button")].find(b => (b.ariaLabel ?? b.textContent).trim() === name);
  async function until(check, ms) {
    for (const end = performance.now() + ms; performance.now() < end; await pause(20)) if (check()) return true;
    return false;
  }

  const panel = document.createElement("div");
  panel.id = "acceptance";
  const say = text => { panel.textContent = text; };
  // The page's policy refuses inline style attributes, not this.
  Object.assign(panel.style, { position: "fixed", insetInline: "0", top: "0", zIndex: "99", padding: "10px", background: "#222", color: "#fff", font: "16px sans-serif", textAlign: "center" });
  addEventListener("DOMContentLoaded", () => document.body.append(panel));

  // When each prompt went out.
  const prompts = [];
  const send = window.fetch;
  window.fetch = function (input, init) {
    if (String(input.url ?? input).endsWith("/SendPrompt")) prompts.push(performance.now());
    return send.call(this, input, init);
  };
  const turns = [];
  addEventListener("slop-voice-turn", ({ detail }) => turns.push(detail));

  if (kind === "read") {
    addEventListener("DOMContentLoaded", () => void read(count));
    return;
  }

  // What the page plays, which is heard a little later than this sees it.
  const taps = new Map();
  // Told of each output as the page first plays through it.
  let onOutput = () => {};
  // oxlint-disable-next-line typescript/unbound-method -- applied to the node it is called on
  AudioNode.prototype.connect = new Proxy(AudioNode.prototype.connect, {
    apply(connect, node, args) {
      if (args[0] instanceof AudioDestinationNode) {
        let tap = taps.get(args[0].context);
        if (!tap) {
          tap = args[0].context.createAnalyser();
          tap.fftSize = 512;
          taps.set(args[0].context, tap);
          onOutput(tap);
        }
        Reflect.apply(connect, node, [tap]);
      }
      return Reflect.apply(connect, node, args);
    },
  });
  // The tone that tells that a request was sent, by its length: nothing that is
  // spoken comes in one piece that short right after a prompt went out.
  // The two clocks may differ by a little.
  let tone = { at: Infinity, from: Infinity, to: -Infinity };
  // oxlint-disable-next-line typescript/unbound-method -- applied to the node it is called on
  AudioBufferSourceNode.prototype.start = new Proxy(AudioBufferSourceNode.prototype.start, {
    apply(start, source, args) {
      const from = performance.now() + Math.max(0, (args[0] ?? 0) - source.context.currentTime) * 1000;
      const { duration = Infinity } = source.buffer ?? {};
      if (duration < 0.12 && from - (prompts.at(-1) ?? -Infinity) < 200) tone = { at: from, from: from - 40, to: from + duration * 1000 + 60 };
      return Reflect.apply(start, source, args);
    },
  });
  const loud = () => (performance.now() < tone.from || performance.now() > tone.to) && [...taps.values()].some(tap => {
    const samples = new Float32Array(tap.fftSize);
    tap.getFloatTimeDomainData(samples);
    return samples.some(s => Math.abs(s) > 0.002);
  });
  async function quietFor(ms, limit) {
    let since = performance.now();
    return until(() => { if (loud()) since = performance.now(); return performance.now() - since > ms; }, limit);
  }

  // The microphone, which hears clips.
  let context, heard;
  navigator.mediaDevices.getUserMedia = () => {
    context ??= new AudioContext();
    heard = context.createMediaStreamDestination();
    return Promise.resolve(heard.stream);
  };
  async function load(name) {
    const clip = await context.decodeAudioData(await (await fetch(`/acceptance/clips/${name}`)).arrayBuffer());
    const samples = clip.getChannelData(0);
    // By 20 ms at a time, so that a click after the last word isn't a word.
    const step = Math.round(clip.sampleRate / 50);
    const levels = Array.from({ length: Math.floor(samples.length / step) }, (_, i) =>
      Math.sqrt(samples.subarray(i * step, (i + 1) * step).reduce((sum, s) => sum + s * s, 0) / step));
    const most = Math.max(...levels);
    const speech = level => level > most * 0.1;
    return { clip, from: levels.findIndex(speech) / 50, to: (levels.findLastIndex(speech) + 1) / 50 };
  }
  function talk({ clip, from, to }) {
    const source = context.createBufferSource();
    source.buffer = clip;
    source.connect(heard);
    source.start();
    const now = performance.now();
    return { began: now + from * 1000, ended: now + to * 1000 };
  }

  // The page wants to know something before it sends.
  const asks = () => !!button("Discard");

  if (kind === "hand") {
    // A test does the talking.
    let loudest = 0;
    Object.assign(window, { acceptance: {
      loud, turns, prompts,
      tones: () => Number.isFinite(tone.at) ? 1 : 0,
      // The microphone hears all that the page plays, as loud as it is.
      hearItself() {
        onOutput = tap => {
          const wire = tap.context.createMediaStreamDestination();
          tap.connect(wire);
          const back = context.createMediaStreamSource(wire.stream);
          const level = context.createAnalyser();
          back.connect(level).connect(heard);
          setInterval(() => {
            const samples = new Float32Array(level.fftSize);
            level.getFloatTimeDomainData(samples);
            loudest = Math.max(loudest, ...samples);
          }, 20);
        };
        for (const tap of taps.values()) onOutput(tap);
      },
      loudest: () => loudest,
      async talk(name) {
        const said = talk(await load(name));
        await until(() => performance.now() > said.ended, 60_000);
      },
    } });
    return;
  }

  async function settle() {
    button("Stop speaking")?.click();
    // A question about what was heard isn't part of a timed turn.
    button("Discard")?.click();
    await quietFor(600, 20_000);
  }

  // One clip, and the turns it began.
  async function turn(name, over) {
    const speech = await load(name);
    prompts.length = turns.length = 0;
    tone = { at: Infinity, from: Infinity, to: -Infinity };
    const said = talk(speech);
    let silentAfter;
    if (over) {
      let last = performance.now();
      await until(() => { if (loud()) last = performance.now(); return performance.now() - last > 300; }, 4000);
      silentAfter = last - said.began;
    }
    await until(() => performance.now() > said.ended, 60_000);
    // When each sound began, as words may come before the reply.
    const began = [];
    let sounds = false;
    const spoke = await until(() => {
      const now = loud();
      if (now && !sounds) began.push(performance.now());
      sounds = now;
      return turns.length > 0 || asks();
    }, 40_000) && turns.length > 0;
    await pause(700); // for the server to have the report too
    const first = turns[0];
    const repliedAt = prompts[0] + (first?.agentWaitMs ?? Infinity);
    const heardAt = began.find(at => at >= repliedAt);
    const wordsAt = began.find(at => at >= prompts[0] && at < repliedAt);
    const since = at => Number.isFinite(at) && prompts.length ? at - prompts[0] : undefined;
    return { clip: name, over, silentAfter, spoke, asked: asks(), prompts: prompts.length, turn: first,
      toneMs: since(tone.at), wordsMs: since(wordsAt),
      // Two clocks that share nothing but the agent's time.
      seenPromptMs: prompts.length ? prompts[0] - said.ended : undefined,
      seenOverheadMs: heardAt && first?.outcome === "spoken" ? heardAt - said.ended - first.agentWaitMs : undefined };
  }

  async function latency() {
    say("Tap Start hands-free, then leave the phone alone with its screen on.");
    await until(() => button("End hands-free") && context, 600_000);
    if (context.state !== "running") await context.resume();
    // Started now, it can wait for hours until the machine is free.
    for (;;) {
      const { go } = await fetch("/acceptance/go").then(r => r.json()).catch(() => ({}));
      if (go) break;
      say("Ready. It starts by itself later. Leave this page open, with the phone on its charger.");
      await pause(5000);
    }
    const { clips } = await (await fetch(`/acceptance/clips?from=${nth ?? 0}&count=${count}`)).json();
    await pause(1000);
    let speaking = false;
    for (const [i, name] of clips.entries()) {
      say(`Turn ${i + 1} of ${clips.length}. Leave the page open.`);
      if (!button("End hands-free")) {
        await post("result", { ended: "hands-free ended by itself", at: i });
        break;
      }
      const over = speaking;
      const result = await turn(name, over);
      // Every fifth reply is talked over by the next clip.
      speaking = i % 5 === 4 && result.spoke && loud();
      if (!speaking) await settle();
      await post("result", result);
    }
    await post("done", {});
    say("Finished. You can close this page.");
  }

  async function read(set) {
    const { sentences } = await (await fetch(`/acceptance/read?set=${set}&count=${nth ?? 20}`)).json();
    const text = document.createElement("p");
    const next = document.createElement("button");
    Object.assign(text.style, { margin: "0 0 10px", whiteSpace: "pre-line" });
    Object.assign(next.style, { padding: "10px 28px", font: "bold 18px sans-serif" });
    const show = (words, label, colour) => {
      text.textContent = words;
      next.textContent = label;
      panel.style.background = colour;
    };
    const [waiting, done] = ["#222", "#14532d"];
    show("Tap Start hands-free below.", "Next", waiting);
    panel.append(text, next);
    next.hidden = true;
    await until(() => button("End hands-free"), 600_000);
    next.hidden = false;
    for (const [i, sentence] of sentences.entries()) {
      const which = `${i + 1} of ${sentences.length}\n“${sentence}”`;
      await post("read/begin", {});
      show(`${which}\nRead it aloud now.`, "Skip", waiting);
      const pressed = new AbortController();
      next.addEventListener("click", () => pressed.abort(), { once: true });
      // It may come in several parts, so go on showing it until Next.
      while (!pressed.signal.aborted) {
        const { words } = await (await fetch("/acceptance/read/heard")).json();
        if (words) show(`${which}\n✓ Heard: ${words}`, "Next", done);
        await until(() => pressed.signal.aborted, 300);
      }
      await post("read/end", { set, i });
    }
    show("Finished. Thank you. You can close this page.", "", done);
    next.remove();
    await post("done", {});
  }

  addEventListener("DOMContentLoaded", () => void latency());
})();
