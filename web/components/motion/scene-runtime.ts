import {
  BufferAttribute,
  BufferGeometry,
  Color,
  Float32BufferAttribute,
  LineBasicMaterial,
  LineSegments,
  Matrix4,
  Mesh,
  PerspectiveCamera,
  Quaternion,
  Scene,
  Vector3,
  WebGLRenderer,
} from "three";
import { OrbitControls } from "three/examples/jsm/controls/OrbitControls.js";
import { studioMaterial } from "./scene-material";

export type SceneMode = "athlete" | "anatomy" | "skeleton";
export type SceneCamera = "front" | "side" | "back" | "oblique";
export type SceneParams = {
  time: number;
  mode: SceneMode;
  camera: SceneCamera;
  equipment: boolean;
  trajectory?: boolean;
  resetKey?: number;
};
type Layout = Record<string, [number, number, number, "f" | "i" | "B"]>;
type Joint = { parent: number | null; inverse_bind: number[] };
type Pack = { rig_id: string; meshes: Record<string, Layout>; joints: Joint[] };
type Motion = {
  format: string;
  file: string;
  rig_id: string;
  joint_count: number;
  times: number[];
  valid: boolean[];
  trail?: ([number, number, number] | null)[];
};
type Message = (message: string) => void;

const ASSETS = "/api/v1/motion-lab/assets";

const RIG_ID = "kinetic-pulldown-v1";
function asset(name: string) {
  return ASSETS + "/" + name + "?v=" + RIG_ID;
}

async function get(url: string, signal: AbortSignal) {
  const response = await fetch(url, { credentials: "same-origin", signal });
  if (!response.ok) throw new Error("3D-данные недоступны.");
  return response;
}

export function neighboringSamples(times: number[], time: number) {
  let left = 0,
    right = times.length - 1;
  while (left < right) {
    const mid = Math.ceil((left + right) / 2);
    if (times[mid] <= time) left = mid;
    else right = mid - 1;
  }
  const next = Math.min(left + 1, times.length - 1);
  const fraction =
    next === left ? 0 : Math.min(1, Math.max(0, (time - times[left]) / (times[next] - times[left])));
  return { left, next, fraction };
}

// Hierarchical rotations must be interpolated before the inverse bind transform.
// The reusable objects below avoid per-joint garbage during video playback.
export function localPaletteSampler(joints: Joint[], rig: Float32Array) {
  const world = joints.map(() => new Matrix4());
  const inverse = joints.map(({ inverse_bind, parent }, i) => {
    if (
      inverse_bind.length !== 16 ||
      inverse_bind.some((v) => !Number.isFinite(v)) ||
      (parent !== null && (!Number.isInteger(parent) || parent < 0 || parent >= i))
    ) {
      throw new Error("Повреждена иерархия суставов.");
    }
    return new Matrix4().fromArray(inverse_bind);
  });
  const position = new Vector3(),
    nextPosition = new Vector3();
  const scale = new Vector3(),
    nextScale = new Vector3();
  const rotation = new Quaternion(),
    nextRotation = new Quaternion();
  const palette = new Matrix4();
  return (left: number, right: number, fraction: number, output: Float32Array) => {
    for (let i = 0; i < joints.length; i++) {
      const a = (left * joints.length + i) * 10,
        b = (right * joints.length + i) * 10;
      position.fromArray(rig, a);
      rotation.fromArray(rig, a + 3).normalize();
      scale.fromArray(rig, a + 7);
      if (fraction > 0 && right !== left) {
        position.lerp(nextPosition.fromArray(rig, b), fraction);
        rotation.slerp(nextRotation.fromArray(rig, b + 3).normalize(), fraction);
        scale.lerp(nextScale.fromArray(rig, b + 7), fraction);
      }
      world[i].compose(position, rotation, scale);
      const parent = joints[i].parent;
      if (parent !== null) world[i].premultiply(world[parent]);
      palette.multiplyMatrices(world[i], inverse[i]).toArray(output, i * 16);
    }
  };
}

function geometry(buffer: ArrayBuffer, layout: Layout) {
  const geo = new BufferGeometry();
  try {
    for (const [name, [offset, count, size, kind]] of Object.entries(layout)) {
      const Type = kind === "f" ? Float32Array : kind === "i" ? Uint32Array : Uint8Array;
      const attr = new BufferAttribute(new Type(buffer, offset, count), size);
      if (name === "f") geo.setIndex(attr);
      else geo.setAttribute(name === "pos" ? "position" : name, attr);
    }
    return geo;
  } catch (error) {
    geo.dispose();
    throw error;
  }
}

function barTrail(motion: Motion) {
  const points: number[] = [];
  for (let i = 1; i < (motion.trail?.length ?? 0); i++) {
    const a = motion.trail![i - 1],
      b = motion.trail![i];
    if (a && b && motion.valid[i - 1] && motion.valid[i]) points.push(...a, ...b);
  }
  const geo = new BufferGeometry();
  geo.setAttribute("position", new Float32BufferAttribute(points, 3));
  return new LineSegments(geo, new LineBasicMaterial({ color: 0x72dafe }));
}

export async function createScene(
  canvas: HTMLCanvasElement,
  base: string,
  signal: AbortSignal,
  notify: Message,
) {
  const [pack, motion] = await Promise.all([
    get(asset("rig-manifest.json"), signal).then((r) => r.json()) as Promise<Pack>,
    get(base + "/motion.json", signal).then((r) => r.json()) as Promise<Motion>,
  ]);
  if (
    pack.rig_id !== RIG_ID ||
    pack.rig_id !== motion.rig_id ||
    (motion.format !== "mat4-f32le" && motion.format !== "local-trs-f32le") ||
    motion.file !== "rig.bin" ||
    !motion.times.length ||
    motion.times.length !== motion.valid.length ||
    pack.joints.length !== motion.joint_count ||
    motion.joint_count !== 56 ||
    motion.times.some((t, i) => !Number.isFinite(t) || (i > 0 && t <= motion.times[i - 1]))
  ) {
    throw new Error("Движение несовместимо с версией 3D-модели.");
  }
  const rig = new Float32Array(await (await get(base + "/rig.bin", signal)).arrayBuffer());
  const localSampler = motion.format === "local-trs-f32le" ? localPaletteSampler(pack.joints, rig) : null;
  const stride = motion.joint_count * (localSampler ? 10 : 16);
  if (rig.length !== stride * motion.times.length) throw new Error("Неполный файл движения.");
  signal.throwIfAborted();

  const renderer = new WebGLRenderer({
    canvas,
    antialias: true,
    alpha: false,
    powerPreference: "high-performance",
  });
  renderer.setPixelRatio(Math.min(2, window.devicePixelRatio || 1));
  const scene = new Scene(),
    camera = new PerspectiveCamera(35, 1, 0.05, 30);
  scene.background = new Color(0x101923);
  const controls = new OrbitControls(camera, canvas);
  controls.enablePan = false;
  controls.minPolarAngle = 0.25;
  controls.maxPolarAngle = Math.PI * 0.84;
  controls.minDistance = 2;
  controls.maxDistance = 8;
  const material = studioMaterial(motion.joint_count);
  // Looking through the weight stack from the front would obscure the arms.
  const towerMaterial = material.clone();
  towerMaterial.uniforms = { ...material.uniforms, opacity: { value: 1 } };
  const direction = new Vector3();
  const meshes = new Map<string, Mesh>(),
    loads = new Map<string, Promise<void>>();
  const trail = barTrail(motion);
  scene.add(trail);
  let params: SceneParams | undefined;
  let active = true,
    lost = false,
    loading = 0,
    generation = 0,
    visiblePose = false;
  let lastTime = NaN;

  function draw() {
    if (!active || lost || document.hidden) return;
    camera.updateMatrixWorld();
    material.uniforms.vp.value.multiplyMatrices(camera.projectionMatrix, camera.matrixWorldInverse);
    material.uniforms.cameraBasis.value.setFromMatrix4(camera.matrixWorldInverse);
    material.uniforms.eye.value.copy(camera.position);
    direction.copy(camera.position).sub(controls.target).normalize();
    const occluded = direction.z > 0.78 && Math.abs(direction.x) < 0.45;
    towerMaterial.transparent = occluded;
    towerMaterial.depthWrite = !occluded;
    towerMaterial.uniforms.opacity.value = occluded ? 0.11 : 1;
    renderer.render(scene, camera);
  }
  const resize = () => {
    if (!active) return;
    const { clientWidth: w, clientHeight: h } = canvas;
    if (!w || !h) return;
    renderer.setSize(w, h, false);
    camera.aspect = w / h;
    camera.fov =
      (360 / Math.PI) * Math.atan(Math.max(params?.equipment ? 3.04 : 2.69, 1.66 / camera.aspect) / 10.2);
    camera.updateProjectionMatrix();
    draw();
  };
  const observer = new ResizeObserver(resize);
  observer.observe(canvas);
  controls.addEventListener("change", draw);
  document.addEventListener("visibilitychange", draw);

  const handleLoss = (event: Event) => {
    event.preventDefault();
    lost = true;
    notify("3D-показ приостановлен. Видео и графики доступны.");
  };
  const handleRestore = () => {
    lost = false;
    notify("");
    draw();
  };
  canvas.addEventListener("webglcontextlost", handleLoss);
  canvas.addEventListener("webglcontextrestored", handleRestore);

  async function load(name: string) {
    const layout = pack.meshes[name];
    if (!layout) throw new Error("В комплекте отсутствует слой модели.");
    const buffer = await (await get(asset(name + ".bin"), signal)).arrayBuffer();
    if (!active) return;
    const mesh = new Mesh(geometry(buffer, layout), name === "tower" ? towerMaterial : material);
    mesh.frustumCulled = false;
    mesh.visible = false;
    meshes.set(name, mesh);
    scene.add(mesh);
  }
  function names(p: SceneParams) {
    const layers = p.mode === "athlete" ? ["surface", "eyes", "hair"] : ["bottom", "bones"];
    if (p.mode === "anatomy") layers.push("muscles");
    layers.push("shoes");
    if (p.equipment) layers.push("handle", "bench", "tower");
    return layers;
  }
  function visibility() {
    if (!params) return;
    const selected = names(params);
    for (const [name, mesh] of meshes) mesh.visible = visiblePose && selected.includes(name);
    trail.visible = visiblePose && Boolean(params.trajectory);
  }
  const matrixA = new Matrix4(),
    matrixB = new Matrix4();
  const posA = new Vector3(),
    posB = new Vector3(),
    scaleA = new Vector3(),
    scaleB = new Vector3();
  const rotA = new Quaternion(),
    rotB = new Quaternion();
  function pose(time: number) {
    const { left, next, fraction } = neighboringSamples(motion.times, time);
    visiblePose = motion.valid[fraction < 0.5 ? left : next];
    if (!visiblePose) return;
    const target: Float32Array = material.uniforms.joints.value;
    if (localSampler) {
      // Hold the only available adjacent sample at the edge of a missing interval.
      localSampler(motion.valid[left] ? left : next, motion.valid[next] ? next : left, fraction, target);
      return;
    }
    if (fraction < 0.0001 || !motion.valid[next] || !motion.valid[left]) {
      const offset = (motion.valid[left] ? left : next) * stride;
      target.set(rig.subarray(offset, offset + stride));
      return;
    }
    // A rigid joint rotates along the shortest arc. Linear matrix blending can collapse a limb.
    for (let j = 0; j < stride; j += 16) {
      matrixA.fromArray(rig, left * stride + j).decompose(posA, rotA, scaleA);
      matrixB.fromArray(rig, next * stride + j).decompose(posB, rotB, scaleB);
      matrixA
        .compose(
          posA.lerp(posB, fraction),
          rotA.slerp(rotB, fraction).normalize(),
          scaleA.lerp(scaleB, fraction),
        )
        .toArray(target, j);
    }
  }
  function set(p: SceneParams) {
    const previous = params;
    params = p;
    if (!previous || previous.camera !== p.camera || previous.resetKey !== p.resetKey) {
      const yaw = ({ front: 0, side: 90, back: 180, oblique: 135 }[p.camera] * Math.PI) / 180;
      controls.target.set(0, 0.995, p.equipment ? 0.19 : 0.03);
      camera.position.set(Math.sin(yaw) * 5.04, 0.8, Math.cos(yaw) * 5.04).add(controls.target);
      controls.update();
    }
    if (!previous || previous.equipment !== p.equipment) resize();
    if (lastTime !== p.time) {
      pose(p.time);
      lastTime = p.time;
    }
    if (!previous || previous.mode !== p.mode || previous.equipment !== p.equipment) {
      const current = ++generation;
      const required = names(p);
      const missing = required.filter((name) => !meshes.has(name));
      if (missing.length) {
        loading = current;
        notify("Загрузка модели…");
        Promise.all(
          missing.map((name) => {
            let promise = loads.get(name);
            if (!promise) {
              promise = load(name).finally(() => loads.delete(name));
              loads.set(name, promise);
            }
            return promise;
          }),
        )
          .then(() => {
            if (!active || generation !== current) return;
            loading = 0;
            notify(visiblePose ? "" : "На этом интервале поза не восстановлена.");
            visibility();
            draw();
          })
          .catch(() => {
            if (active && generation === current) notify("Не удалось загрузить слой модели.");
          });
      } else loading = 0;
    }
    if (!loading && !lost) notify(visiblePose ? "" : "На этом интервале поза не восстановлена.");
    visibility();
    draw();
  }
  function dispose() {
    active = false;
    observer.disconnect();
    controls.dispose();
    document.removeEventListener("visibilitychange", draw);
    canvas.removeEventListener("webglcontextlost", handleLoss);
    canvas.removeEventListener("webglcontextrestored", handleRestore);
    for (const mesh of meshes.values()) mesh.geometry.dispose();
    trail.geometry.dispose();
    trail.material.dispose();
    towerMaterial.dispose();
    material.dispose();
    renderer.dispose();
  }
  return { set, dispose };
}
