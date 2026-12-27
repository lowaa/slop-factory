// Readable is a store as whoever only shows it has it.
export type Readable<T> = Pick<Store<T>, "snapshot" | "subscribe">;

// Store is a value that a component can read with useSyncExternalStore.
export class Store<T> {
  private value: T;
  private readonly listeners = new Set<() => void>();

  constructor(value: T) {
    this.value = value;
  }

  readonly snapshot = () => this.value;

  readonly subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };

  set(value: T) {
    if (Object.is(value, this.value)) return;
    this.value = value;
    for (const listener of this.listeners) listener();
  }
}
