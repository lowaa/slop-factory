// What a reader's place is kept by. The smaller the block, the less moves when
// the page's width changes.
const blocks = "article, p, li, pre, tr, h1, h2, h3, h4, h5, h6";

// A gap this small is a fraction of a pixel's rounding.
const rounding = 2;
// Near enough to the end, for someone scrolling down to it.
const near = 8;

// Follower keeps a scrolling list at its end as the list grows, until the user
// scrolls up. From then on it keeps what they are reading where it is on
// screen, whatever changes around it, until they are back at the end.
//
// A scroll event doesn't say who scrolled, and comes after the layout may have
// changed again. So the user is taken to have scrolled only when the list is
// somewhere that neither this class nor the browser's clamping put it. The list
// needs overflow-anchor: none, as the browser's own anchoring looks the same.
export class Follower {
  private readonly node: HTMLElement;
  private readonly changed: (following: boolean) => void;
  private readonly observer: ResizeObserver;
  private following: boolean;
  // Where the list was last known to be.
  private top: number;
  // Where on screen the reader has put it. There is none until they have
  // scrolled: a list opened part of the way up keeps the position it was given
  // while the page is still being laid out around it.
  private place?: { block: Element; y: number };
  private hidden = false;

  // changed is told when the user's own scrolling starts or stops following.
  constructor(node: HTMLElement, following: boolean, changed: (following: boolean) => void) {
    this.node = node;
    this.following = following;
    this.changed = changed;
    this.top = node.scrollTop;
    this.settle();
    // What is around the list grows and shrinks, and so does the screen.
    this.observer = new ResizeObserver(this.settle);
    this.observer.observe(node);
  }

  close() {
    this.observer.disconnect();
  }

  // follow goes to the end and stays there, or stays where the list is now.
  // The list may still be gliding, which says nothing against what was asked.
  follow(following: boolean) {
    this.following = following;
    if (!this.shown()) return;
    this.mark();
    this.hold();
  }

  // Call after the list's content has changed.
  settle = () => {
    // A hidden list has no position to read, and may come back without its own.
    if (!this.shown()) {
      this.hidden = true;
      return;
    }
    if (this.hidden) this.hidden = false;
    else this.look();
    this.hold();
  };

  // Call on every scroll event.
  scrolled = () => {
    if (!this.hidden && this.shown()) this.look();
  };

  private shown() {
    return this.node.getClientRects().length > 0;
  }

  private look() {
    const { scrollTop, scrollHeight, clientHeight } = this.node;
    const end = scrollHeight - clientHeight;
    const expected = Math.min(this.top, end);
    if (Math.abs(scrollTop - expected) <= 1) {
      this.top = expected;
      return;
    }
    const following = end - scrollTop < (scrollTop < expected ? rounding : near);
    this.top = scrollTop;
    this.mark();
    if (following === this.following) return;
    this.following = following;
    this.changed(following);
  }

  private hold() {
    const { node, place } = this;
    if (this.following) node.scrollTop = node.scrollHeight;
    else if (place?.block.isConnected) {
      const moved = place.block.getBoundingClientRect().top - place.y;
      if (Math.abs(moved) >= 1) node.scrollTop += moved;
    } else if (place) this.mark();
    this.top = node.scrollTop;
  }

  // The last block to begin above the top edge: whatever is added after it,
  // even to the message being read, leaves it where it is.
  private mark() {
    const edge = this.node.getBoundingClientRect().top + 1;
    const all = Array.from(this.node.querySelectorAll(blocks)).filter(block => block.getClientRects().length);
    const block = all.findLast(each => each.getBoundingClientRect().top <= edge) ?? all.at(0);
    this.place = block && { block, y: block.getBoundingClientRect().top };
  }
}
