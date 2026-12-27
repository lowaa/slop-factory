// Notices are what the page shows of what just happened. Most make way for the next.
// One that is the only word on something the user said is kept until they do something:
// whatever happens meanwhile may well come at the same moment, and would hide it.
export type Notices = readonly { text: string; kept: boolean }[];

export const noNotices: Notices = [];

const also = (notices: Notices, text: string, kept: boolean): Notices => [...notices.filter(one => one.text !== text), { text, kept }];

export const onlyKept = (notices: Notices) => notices.filter(({ kept }) => kept);

export const withNotice = (notices: Notices, text: string) => also(onlyKept(notices), text, false);

export const withKept = (notices: Notices, text: string) => also(notices, text, true);

export const has = (notices: Notices, text: string) => notices.some(one => one.text === text);

export const without = (notices: Notices, text: string) => notices.filter(one => one.text !== text);

export const textOf = (notices: Notices) => notices.map(({ text }) => text).join(" ") || undefined;
