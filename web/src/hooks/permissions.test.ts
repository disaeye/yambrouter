import { describe, expect, it } from "vitest";
import { readonlyReason } from "./permissions";

describe("readonlyReason", () => {
  it("explains a readonly token and names the actor", () => {
    const reason = readonlyReason({ actor: "ops-ro", scope: "readonly", canWrite: false, loading: false });
    expect(reason).toContain("ops-ro");
    expect(reason).toContain("只读");
  });

  it("says nothing for a writable token", () => {
    expect(readonlyReason({ actor: "admin", scope: "admin", canWrite: true, loading: false })).toBeUndefined();
  });
});
