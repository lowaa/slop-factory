import { ignored, type AnyMove, type Happening, type Regions, type Snapshot, type Statechart, type Where } from "../voice/chart/statechart";

// What the chart leaves to whoever carries it out, as far as a rule asks of it:
// which timers run, for one.
type World = object;

export interface Exploring<R extends Regions<E>, C extends object, E extends Happening, F extends object, W extends World> {
  chart: Statechart<R, C, E, F>;
  world: W;
  // All that could happen there, those that come too late included.
  events: (at: Snapshot<R, C>, world: W) => E[];
  // What the event itself makes of the world, and then each of the effects.
  begin: (world: W, event: E) => W;
  carryOut: (world: W, effect: F) => W;
  // What an effect has happen, before the next one is carried out.
  follows: (effect: F, world: W) => E | undefined;
  // Tells apart what is to be explored apart.
  key: (at: Snapshot<R, C>, world: W) => unknown;
}

export interface Place<R, C, E, W> {
  snapshot: Snapshot<R, C>;
  world: W;
  // What led here, for a failure to tell.
  came?: { from: Place<R, C, E, W>; event: E };
}

// pathTo is the events that lead to a place.
export function pathTo<R, C, E, W>({ came }: Place<R, C, E, W>): E[] {
  return came ? [...pathTo(came.from), came.event] : [];
}

export interface Step<R, C, E, F, W> {
  from: Place<R, C, E, W>;
  event: E;
  effects: F[];
  // What the chart made of it, and the first place found that is no different.
  after: Snapshot<R, C>;
  to: Place<R, C, E, W>;
}

// Taken is one move of a region, and what it had done.
export interface Taken {
  region: string;
  state: string;
  event: string;
  // Which of the state's moves at that event.
  index: number;
  move: Pick<AnyMove<never, never, never>, "when" | "to">;
  effects: Set<string>;
}

export function groupBy<T>(all: Iterable<T>, by: (one: T) => string) {
  const groups = new Map<string, T[]>();
  for (const one of all) groups.set(by(one), [...groups.get(by(one)) ?? [], one]);
  return groups;
}

// movesOf is every move of a chart, by its name, with nothing done yet.
function movesOf<R extends Regions<E>, C extends object, E extends Happening, F extends object>(chart: Statechart<R, C, E, F>) {
  return new Map(chart.everywhere().flatMap(where => {
    const moves = chart.moves(where);
    return !moves || moves === ignored ? [] : moves.map((move, index): [string, Taken] => [nameOf(where, index), { ...where, index, move, effects: new Set() }]);
  }));
}

const nameOf = <E extends Happening>({ region, state, event }: Where<E>, index: number) => `${region}.${state} at ${event}, ${index + 1}`;

// explore has every event happen in every state that can be reached.
export function explore<R extends Regions<E>, C extends object, E extends Happening, F extends { do: string; timer?: string }, W extends World>(
  { chart, world, events, begin, carryOut, follows, key }: Exploring<R, C, E, F, W>,
) {
  const places = new Map<string, Place<R, C, E, W>>();
  const steps: Step<R, C, E, F, W>[] = [];
  const moves = movesOf(chart);
  const untaken = new Set(moves.keys());
  const arrive = (place: Place<R, C, E, W>) => {
    const id = JSON.stringify(key(place.snapshot, place.world));
    const known = places.get(id);
    if (!known) places.set(id, place);
    return known ?? place;
  };

  const note = ({ at, context }: Snapshot<R, C>, event: E) => {
    for (const region of Object.keys(chart.regions)) {
      const where = { region, state: String(at[region]), event: event.type };
      const there = chart.moves(where);
      if (!there || there === ignored) continue;
      const index = there.findIndex(({ when }) => !when || when.holds(context, event, at));
      const name = nameOf(where, index);
      untaken.delete(name);
      for (const { do: what, timer } of there[index].act?.(context, event).do ?? []) moves.get(name)!.effects.add(timer ? `${what} ${timer}` : what);
    }
  };

  // happen is the event with all that follows from it.
  const happen = (from: Snapshot<R, C>, before: W, event: E): { snapshot: Snapshot<R, C>; world: W; effects: F[] } => {
    note(from, event);
    const { snapshot, effects } = chart.next(from, event);
    const now = { snapshot, world: begin(before, event), effects: [] as F[] };
    for (const effect of effects) {
      now.effects.push(effect);
      now.world = carryOut(now.world, effect);
      const next = follows(effect, now.world);
      if (!next) continue;
      const then = happen(now.snapshot, now.world, next);
      Object.assign(now, { snapshot: then.snapshot, world: then.world });
      now.effects.push(...then.effects);
    }
    return now;
  };

  arrive({ snapshot: chart.begin(), world });
  // A map gives what is added to it while it is gone through, too.
  for (const from of places.values()) {
    for (const event of events(from.snapshot, from.world)) {
      const { effects, ...reached } = happen(from.snapshot, from.world, event);
      const { snapshot } = reached;
      const to = arrive({ ...reached, came: { from, event } });
      steps.push({ from, event, effects, after: snapshot, to });
    }
  }
  return { places: [...places.values()], steps, moves: [...moves.values()], untaken: [...untaken] };
}

// stuck is the places that nothing leads on from to where the user wants to be.
export function stuck<R, C, E, F, W>(places: Place<R, C, E, W>[], steps: Step<R, C, E, F, W>[], good: (place: Place<R, C, E, W>) => boolean) {
  const before = new Map<Place<R, C, E, W>, Place<R, C, E, W>[]>(places.map(place => [place, []]));
  for (const { from, to } of steps) before.get(to)!.push(from);
  const fine = new Set(places.filter(good));
  for (const place of fine) for (const from of before.get(place)!) fine.add(from);
  return places.filter(place => !fine.has(place));
}
