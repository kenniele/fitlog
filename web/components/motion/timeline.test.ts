import { describe, expect, it } from "vitest";
import { findFrame, adjacentFrame, isPulldown } from "./timeline";

describe("video clock", () => {
  const frames = [{ t: 0 }, { t: 0.041 }, { t: 0.109 }];
  it("finds the displayed sample for nonuniform timestamps and clamps seeks", () => {
    expect(
      [-1, 0.04, 0.041, 0.108, 8].map((t) => findFrame(frames, t)),
    ).toEqual([0, 0, 1, 1, 2]);
    expect(adjacentFrame(frames, 0.08, -1)).toBe(0.041);
    expect(adjacentFrame(frames, 0.041, -1)).toBe(0);
    expect(adjacentFrame(frames, 0.041, 1)).toBe(0.109);
  });
  it("restricts the profile to compatible exercises", () => {
    expect(isPulldown("Тяга верхнего блока к груди широким хватом")).toBe(true);
    expect(isPulldown("Тяга верхнего блока узким хватом")).toBe(false);
    expect(isPulldown("Жим лёжа")).toBe(false);
  });
});
