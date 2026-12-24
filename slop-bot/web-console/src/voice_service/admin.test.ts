import { Code } from "@connectrpc/connect";
import { describe, expect, it, vi } from "vitest";
import { adminKey, refuse, ServiceBench } from "../test/voice_service";

const standing = (bench: ServiceBench) => bench.admin.standing.snapshot();

describe("finding out where administration stands", () => {
  it.each([
    [Code.Unauthenticated, "locked"], [Code.Unimplemented, "off"], [Code.PermissionDenied, "insecure"],
  ])("goes by the refusal %i, without a key", async (code, want) => {
    const bench = new ServiceBench();
    bench.gate = () => code;
    await bench.admin.look();
    expect(standing(bench)).toBe(want);
    expect(bench.calls.map(({ key }) => key)).toEqual([null]);
  });

  it.each([[true, "old"], [false, "unreachable"]])("tells a Slop Voice without administration from none (voice answers: %s)", async (answers, want) => {
    const bench = new ServiceBench();
    bench.gate = () => Code.Unknown;
    bench.voiceAnswers = answers;
    await bench.admin.look();
    expect(standing(bench)).toBe(want);
  });

  it.each([
    { secure: false }, { address: "http://192.0.2.1:7440" }, { address: "http://127.0.0.1.example.test:7440" },
  ])("calls nothing where a key could be read on the way: %o", async options => {
    const bench = new ServiceBench(options);
    await bench.admin.look();
    await bench.admin.unlock(adminKey);
    expect(standing(bench)).toBe("insecure");
    expect(bench.calls).toEqual([]);
  });

  it.each(["http://localhost:7440", "http://127.0.0.1:7440", "http://[::1]:7440"])("takes this machine's own address, %s", async address => {
    const bench = new ServiceBench({ address });
    await bench.admin.unlock(adminKey);
    expect(standing(bench)).toBe("open");
  });
});

describe("the admin key", () => {
  it("opens, goes with every call, and is forgotten when told", async () => {
    const bench = new ServiceBench();
    expect(await bench.admin.unlock(adminKey)).toBe(true);
    await bench.admin.client.listModels({});
    bench.admin.lock();
    expect(standing(bench)).toBe("locked");
    await bench.admin.client.listModels({}).catch(() => {});
    expect(bench.calls.map(({ key }) => key)).toEqual([adminKey, adminKey, null]);
  });

  it.each(["wrong-key", "ключ", "two words"])("is asked for again if it is wrong: %s", async key => {
    const bench = new ServiceBench();
    expect(await bench.admin.unlock(key)).toBe(true);
    expect(standing(bench)).toBe("refused");
    await bench.admin.client.getHardware({}).catch(() => {});
    expect(bench.calls.at(-1)?.key).toBeNull();
  });

  it("is dropped as soon as any call is refused for it", async () => {
    const bench = new ServiceBench();
    await bench.admin.unlock(adminKey);
    bench.gate = () => Code.Unauthenticated;
    await bench.admin.client.getHardware({}).catch(() => {});
    expect(standing(bench)).toBe("refused");
    await bench.admin.client.getHardware({}).catch(() => {});
    expect(bench.calls.at(-1)?.key).toBeNull();
  });

  it("outlives a refusal of the one before it", async () => {
    const bench = new ServiceBench();
    const held: (() => void)[] = [];
    bench.answers.getHardware = async () => { await new Promise<void>(done => { held.push(done); }); return refuse(Code.Unauthenticated)(); };
    await bench.admin.unlock(adminKey);
    const late = bench.admin.client.getHardware({}).catch(() => {});
    await vi.waitFor(() => expect(held).toHaveLength(1));
    const next = adminKey + "-next";
    bench.gate = () => undefined;
    await bench.admin.unlock(next);
    held[0]();
    await late;
    expect(standing(bench)).toBe("open");
  });

  it("isn't kept when nobody answered, and isn't called wrong", async () => {
    const bench = new ServiceBench();
    await bench.admin.look();
    bench.gate = () => Code.Unavailable;
    expect(await bench.admin.unlock(adminKey)).toBe(false);
    expect(standing(bench)).toBe("locked");
    await bench.admin.client.getHardware({}).catch(() => {});
    expect(bench.calls.at(-1)?.key).toBeNull();
  });

  it("is right even if what lies behind it has a fault", async () => {
    const bench = new ServiceBench();
    bench.answers.getHealth = refuse(Code.Internal);
    await bench.admin.unlock(adminKey);
    expect(standing(bench)).toBe("open");
  });

  it("stays when another method is missing, but not when administration goes off", async () => {
    const bench = new ServiceBench();
    bench.answers.getHardware = refuse(Code.Unimplemented);
    await bench.admin.unlock(adminKey);
    await bench.admin.client.getHardware({}).catch(() => {});
    expect(standing(bench)).toBe("open");
    bench.gate = () => Code.Unimplemented;
    await bench.admin.client.getHealth({}).catch(() => {});
    expect(standing(bench)).toBe("off");
  });
});
