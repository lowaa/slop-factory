// AnswerWindow says when a question that is read out may be answered by an
// open microphone: only once it has been heard to its end. What began while it
// was being read may be the question's own words, heard through the
// microphone, and a "yes" among them would answer it.
export class AnswerWindow {
  // The question being read out, and the one that may be answered now.
  private reading?: string;
  private open?: string;
  // The parts of it still to be heard.
  private left = 0;
  private waiting?: ReturnType<typeof setTimeout>;

  // reads closes the window on a question that is on its way to being read,
  // in that many parts.
  reads(id: string, parts = 1) {
    this.close();
    this.reading = id;
    this.left = parts;
  }

  // read is the end of a part of its reading. After the last, the device can
  // still be sounding the end of it for lagMs, so the window opens after that.
  read(id: string, lagMs: number, opened: () => void) {
    if (this.reading !== id || this.waiting !== undefined || --this.left > 0) return;
    const open = () => {
      this.waiting = this.reading = undefined;
      this.open = id;
      opened();
    };
    if (lagMs > 0) this.waiting = setTimeout(open, lagMs);
    else open();
  }

  // unread is for one that won't be read out, which there is nothing to
  // mistake for an answer.
  unread(id: string) {
    if (this.reading !== id) return;
    this.reading = undefined;
    this.open = id;
  }

  // awaits reports whether it will open on that question by itself.
  awaits(id: string | undefined) {
    return id !== undefined && this.reading === id;
  }

  answers(id: string | undefined) {
    return id !== undefined && this.open === id;
  }

  close() {
    clearTimeout(this.waiting);
    this.waiting = undefined;
    this.reading = this.open = undefined;
  }
}
