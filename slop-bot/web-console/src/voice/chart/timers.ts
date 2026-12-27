// Timers are the desk's, each by its name, or by what it is for. One that is started anew begins again.
export class Timers<Name> {
  private readonly running = new Map<Name, ReturnType<typeof setTimeout>>();

  start(name: Name, ms: number, over: () => void) {
    this.stop(name);
    this.running.set(name, setTimeout(() => {
      this.running.delete(name);
      over();
    }, ms));
  }

  stop(name: Name) {
    clearTimeout(this.running.get(name));
    this.running.delete(name);
  }
}
