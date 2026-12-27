import { enqueueActions, initialTransition, setup, transition } from "xstate";

// A statechart of our own words, on XState's pure transition function. Nothing
// else imports XState (.oxlintrc.json). It decides and does nothing: what is to
// be done comes back as a list of effects, for whoever asked to carry out.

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

// chosen is the move that a state makes of an event.
export function chosen<C, E, F>(moves: readonly AnyMove<C, E, F>[], { at, context }: { at: At; context: C }, event: E) {
  return moves.findIndex(({ when }) => !when || when.holds(context, event, at));
}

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

// Told is an event as XState is given it.
interface Told<E> {
  type: string;
  event: E;
  at: At;
}

export class Statechart<R extends Regions<E>, C extends object, E extends Happening, F extends object> {
  readonly regions: R;
  private readonly machine;

  constructor({ regions, context }: { regions: R; context: C }) {
    this.regions = regions;
    this.machine = this.build(context);
  }

  begin(): Snapshot<R, C> {
    return this.plain(initialTransition(this.machine)[0]);
  }

  next({ at, context }: Snapshot<R, C>, event: E): { snapshot: Snapshot<R, C>; effects: F[] } {
    // A guard isn't told of the other regions' states by itself.
    const [after, actions] = transition(this.machine, this.machine.resolveState({ value: at, context }), { type: event.type, event, at });
    return { snapshot: this.plain(after), effects: actions.flatMap(({ type, params }) => type === "effect" ? [params] : []) };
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

  private plain({ value, context }: { value: unknown; context: C }): Snapshot<R, C> {
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the states are those of the regions it was built of
    return { at: value as StatesOf<R>, context };
  }

  private build(context: C) {
    const { createMachine } = setup({
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion, typescript/no-unnecessary-type-assertion -- how XState is told of types
      types: {} as { context: C; events: Told<E> },
      // Never run: the caller carries out what it was given.
      actions: { effect: (_args, _effect: F) => {} },
    });
    const states: Record<string, { initial: string; states: Record<string, { on: Record<string, object> }> }> = {};
    for (const [name, { starts, states: all }] of Object.entries(this.regions)) {
      states[name] = { initial: starts, states: Object.fromEntries(Object.keys(all).map(state => [state, { on: {} }])) };
    }
    for (const where of this.everywhere()) states[where.region].states[where.state].on[where.event] = this.translate(where);
    return createMachine({ type: "parallel", context, states });
  }

  private translate(where: Where<E>) {
    const moves = this.moves(where);
    if (!moves || moves === ignored) return {};
    if (moves.findIndex(({ when }) => !when) !== moves.length - 1) {
      throw new Error(`${where.region}.${where.state} at ${where.event}: the last move, and only that, has no condition`);
    }
    return moves.map(({ when, to, act }) => ({
      target: to,
      guard: when && (({ context, event: { event, at } }: { context: C; event: Told<E> }) => when.holds(context, event, at)),
      actions: act && enqueueActions<C, Told<E>, undefined, Told<E>, never, never, never, never, never>(({ context, event: { event }, enqueue }) => {
        const { keep, do: effects = [] } = act(context, event);
        if (keep) enqueue.assign(keep);
        // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- it isn't told in here which actions there are
        for (const params of effects) enqueue({ type: "effect", params } as never);
      }),
    }));
  }
}
