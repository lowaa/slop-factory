// One thing the page keeps up to date. A poll never overlaps one still
// running, and an asked-for refresh that arrives meanwhile runs once more
// afterwards. Each thing has its own, so one that hangs holds up no other.
export class Refresher {
  private readonly load: () => Promise<void>;
  private running: Promise<void> | null = null;
  private again = false;

  constructor(load: () => Promise<void>) {
    this.load = load;
  }

  poll(): void {
    if (!this.running) void this.run();
  }

  run(): Promise<void> {
    if (this.running) {
      this.again = true;
      return this.running;
    }
    this.running = this.loop().finally(() => {
      this.running = null;
    });
    return this.running;
  }

  private async loop(): Promise<void> {
    this.again = false;
    await this.load();
    if (this.again) await this.loop();
  }
}
