// A statechart as a table: regions side by side, each with states that say what
// they do at each event. It decides and does nothing: what is to be done comes
// back as a list of effects, for whoever asked to carry out.
//
// It is our own as this is all that the Voice page needs, and XState took 12 kB
// and three times as long to do it. Once states within states, or history, are
// needed, go back to XState behind this same interface: statechart.test.ts is
// what another engine has to pass.

export interface Happening {
  type: string;
}

// The state that each region is in, by its name.
export type At = Readonly<Record<string, string>>;

export interface Condition<C, E> {
  // As the drawing has it.
  name: string;
  // at is how it was before the event, for what depends on another region.
  holds: (context: C, event: E, at: At) => boolean;
}

export interface Outcome<C, F> {
  // What changes of the context.
  keep?: Partial<C>;
  do?: F[];
}

// What a region does at an event: the first of several whose condition holds.
export interface Move<S, C, E, F> {
  when?: Condition<C, E>;
  // Without it, the region stays in its state.
  to?: S;
  act?: (context: C, event: E) => Outcome<C, F>;
}

// For an event that means nothing in a state, on purpose.
export const ignored = "ignored";

// Region is one of the things that go on side by side. K is every event that it
// has anything to do with, and each of its states says what it does at each of
// them, so that one that nobody thought of doesn't compile.
export interface Region<S extends string, K extends E["type"], C, E extends Happening, F> {
  starts: S;
  states: Record<S, { [T in K]: typeof ignored | readonly Move<S, C, Extract<E, { type: T }>, F>[] }>;
}

// AnyMove is one of whichever region.
export interface AnyMove<C, E, F> {
  when?: Condition<C, E>;
  to?: string;
  act?: (context: C, event: E) => Outcome<C, F>;
}

// Regions are any, by name.
export type Regions<E extends Happening> = Record<string, { starts: string; states: Record<string, { [T in E["type"]]?: unknown }> }>;

type StatesOf<R> = { [N in keyof R]: R[N] extends { states: infer S } ? keyof S : never };

export interface Snapshot<R, C> {
  // The state that each region is in.
  at: StatesOf<R>;
  context: C;
}

// Where a move is: in which region and state, at which event.
export interface Where<E extends Happening> {
  region: string;
  state: string;
  event: E["type"];
}

export class Statechart<R extends Regions<E>, C extends object, E extends Happening, F extends object> {
  readonly regions: R;
  private readonly context: C;

  constructor({ regions, context }: { regions: R; context: C }) {
    this.regions = regions;
    this.context = context;
    for (const [region, { starts }] of Object.entries(regions)) this.check(region, starts);
    for (const { region, state, event } of this.everywhere()) {
      const moves = this.moves({ region, state, event });
      if (!moves || moves === ignored) continue;
      if (!moves.length || moves.findIndex(({ when }) => !when) !== moves.length - 1) {
        throw new Error(`${region}.${state} at ${event}: the last move, and only that, has no condition`);
      }
      for (const { to = state } of moves) this.check(region, to);
    }
  }

  begin(): Snapshot<R, C> {
    const at = Object.fromEntries(Object.entries(this.regions).map(([region, { starts }]) => [region, starts]));
    return this.snapshot(at, this.context);
  }

  // next has every region decide by how it was before the event. What each
  // changes of the context, the ones after it are given to go on from.
  next({ at, context }: Snapshot<R, C>, event: E): { snapshot: Snapshot<R, C>; effects: F[] } {
    const decided = Object.entries<string>(at).map(([region, state]) => {
      const moves = this.moves({ region, state, event: event.type });
      return { region, move: moves === ignored ? undefined : moves?.find(({ when }) => !when || when.holds(context, event, at)) };
    });
    const now: Record<string, string> = { ...at };
    let after = context;
    const effects: F[] = [];
    for (const { region, move } of decided) {
      const { keep, do: more = [] } = move?.act?.(after, event) ?? {};
      now[region] = move?.to ?? now[region];
      // Another one each time, as an effect may hold on to what the act was given.
      if (keep) after = Object.assign({ ...after }, keep);
      effects.push(...more);
    }
    return { snapshot: this.snapshot(now, after), effects };
  }

  // moves is what may be done there, in order: undefined if the region has nothing
  // to do with the event.
  moves({ region, state, event }: Where<E>): typeof ignored | readonly AnyMove<C, E, F>[] | undefined {
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- Region has checked each against its own event
    return this.regions[region].states[state][event] as ReturnType<typeof this.moves>;
  }

  // everywhere is every state of every region at every event it knows.
  everywhere(): Where<E>[] {
    return Object.entries(this.regions).flatMap(([region, { states }]) => Object.entries(states).flatMap(([state, all]) =>
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- its keys are nothing else
      (Object.keys(all) as E["type"][]).map(event => ({ region, state, event }))));
  }

  private check(region: string, state: string) {
    if (!Object.hasOwn(this.regions[region].states, state)) throw new Error(`${region} has no state ${state}`);
  }

  private snapshot(at: Record<string, string>, context: C): Snapshot<R, C> {
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the states are those of its regions
    return { at: at as StatesOf<R>, context };
  }
}
