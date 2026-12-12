import { describe, expect, it } from "vitest";
import { localPaletteSampler, neighboringSamples } from "./scene-runtime";

describe("motion on the media clock", () => {
  const times = [0, 0.07, 0.27, 0.3, 1.44];
  it("uses adjacent timestamps on an irregular timeline", () => {
    expect(neighboringSamples(times, 0.17)).toMatchObject({ left: 1, next: 2 });
    expect(neighboringSamples(times, 0.17).fraction).toBeCloseTo(0.5);
    expect(neighboringSamples(times, 0.27)).toEqual({ left: 2, next: 3, fraction: 0 });
  });
  it("holds the boundary pose at both ends", () => {
    expect(neighboringSamples(times, -0.1)).toEqual({ left: 0, next: 1, fraction: 0 });
    expect(neighboringSamples(times, 4)).toEqual({ left: 4, next: 4, fraction: 0 });
  });
});

it("interpolates in parent space before applying each inverse bind matrix", () => {
  const identity = [1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1];
  const childInverse = [...identity];
  childInverse[12] = -1;
  const joints = [
    { parent: null, inverse_bind: identity },
    { parent: 0, inverse_bind: childInverse },
  ];
  const rootA = [0, 0, 0, 0, 0, 0, 1, 1, 1, 1];
  const rootB = [0, 0, 0, 0, 0, 1, 0, 1, 1, 1];
  const child = [1, 0, 0, 0, 0, 0, 1, 1, 1, 1];
  const source = new Float32Array([...rootA, ...child, ...rootB, ...child]);
  const matrices = new Float32Array(32);
  localPaletteSampler(joints, source)(0, 1, 0.5, matrices);
  // Bind-space joint at (1,0,0) now lies at (0,1,0) after a 90° turn.
  expect(matrices[16] + matrices[28]).toBeCloseTo(0);
  expect(matrices[17] + matrices[29]).toBeCloseTo(1);
  expect(Math.hypot(matrices[16], matrices[17], matrices[18])).toBeCloseTo(1);
});
