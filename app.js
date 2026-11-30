"use strict";

const MAX_OBJECTS = 24;
const ROOM_MIN = [-5, 0, -6];
const ROOM_MAX = [5, 5, 6];
const DEFAULT_MATERIAL = { reflection: 50, emission: 0, transparency: 0, color: "#969696" };
const SHAPE_NAMES = { sphere: "Сфера", box: "Куб" };
const START_CAMERA = { position: [0.05, 1.85, 4.7], yaw: 0, pitch: -0.085 };
const MAX_SAMPLES = 96;
const MOVEMENT_KEYS = ["KeyW", "KeyA", "KeyS", "KeyD"];
const byId = (id) => document.getElementById(id);

const canvas = byId("scene");
const viewer = canvas.closest(".viewer");
const objectList = byId("objects");
const properties = byId("properties");
const addButton = byId("add-object");
const captureButton = byId("capture");
const editorStatus = byId("editor-status");
const inputStatus = byId("input-status");
const positionInputs = ["x", "y", "z"].map((axis) => byId("position-" + axis));
const sizeInput = byId("size");
const colorInput = byId("color");
const sliders = ["reflection", "emission", "transparency"].map((key) => ({
  key, input: byId(key), output: byId(key + "-value"),
}));

let nextId = 1;
let sceneDirty = true;
let camera = { ...START_CAMERA, position: [...START_CAMERA.position] };
let panorama = false;
let renderer;
let frameRequest = 0;
let lastFrame = null;
let interactionEnds = 0;
let samples = 0;
const keys = new Set();

function createObject(type, position, size, changes = {}, name = SHAPE_NAMES[type] + " " + nextId) {
  return { id: nextId++, type, name, position, size, ...DEFAULT_MATERIAL, ...changes };
}

const objects = [
  createObject("sphere", [-1.45, 1.18, -0.95], 1.18, { reflection: 91, color: "#d8dbe1" }, "Зеркальная сфера"),
  createObject("box", [1.58, 0.87, -1.9], 0.87, { reflection: 19, color: "#e19a56" }, "Янтарный куб"),
  createObject("sphere", [1.01, 0.76, 0.5], 0.76, { reflection: 8, transparency: 93, color: "#70def0" }, "Стеклянная сфера"),
  createObject("box", [-0.7, 4.48, -1.7], 0.49, { reflection: 0, emission: 85, color: "#fff2d9" }, "Потолочный свет"),
  createObject("sphere", [2.8, 2.78, -3.6], 0.52, { reflection: 0, emission: 28, color: "#93dbff" }, "Голубой свет"),
];
let selected = objects[0];

function clamp(value, min, max) {
  return Math.min(max, Math.max(min, value));
}

function rgbFromHex(hex) {
  return [1, 3, 5].map((offset) => Number.parseInt(hex.slice(offset, offset + 2), 16));
}

function linearFromSrgb(channel) {
  const value = channel / 255;
  return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
}

function cameraBasis() {
  const sy = Math.sin(camera.yaw);
  const cy = Math.cos(camera.yaw);
  const sp = Math.sin(camera.pitch);
  const cp = Math.cos(camera.pitch);
  return [
    cy, 0, sy,             // Right
    -sy * sp, cp, cy * sp, // Up
    sy * cp, sp, -cy * cp, // Forward
  ];
}

function setStatus(element, message = "") {
  element.textContent = message;
  element.hidden = !message;
}

function scheduleFrame() {
  if (renderer && !frameRequest) frameRequest = requestAnimationFrame(drawFrame);
}

function invalidate(interactive = false) {
  samples = 0;
  interactionEnds = interactive ? performance.now() + 140 : 0;
  scheduleFrame();
}

function renderObjectList() {
  objectList.replaceChildren();
  for (const object of objects) {
    const row = document.createElement("li");
    const button = document.createElement("button");
    const swatch = document.createElement("span");
    const name = document.createElement("span");
    const light = document.createElement("span");

    button.type = "button";
    button.dataset.id = object.id;
    button.setAttribute("aria-pressed", String(object === selected));
    swatch.className = "object-shape " + object.type;
    name.textContent = object.name;
    light.className = "object-light";
    light.textContent = "✦";
    light.title = "Источник света";
    swatch.style.backgroundColor = object.color;
    light.hidden = object.emission === 0;
    button.append(swatch, name, light);
    row.append(button);
    objectList.append(row);
  }
  byId("object-count").textContent = objects.length + " / " + MAX_OBJECTS;
  addButton.disabled = objects.length >= MAX_OBJECTS;
}

function showProperties() {
  properties.hidden = !selected;
  if (!selected) return;
  for (const slider of sliders) {
    slider.input.value = selected[slider.key];
    slider.output.value = slider.input.value + "%";
  }
  colorInput.value = selected.color;
  byId("color-value").value = "RGB " + rgbFromHex(selected.color).join(", ");
  for (const [axis, input] of positionInputs.entries()) {
    input.min = rounded(ROOM_MIN[axis] + selected.size);
    input.max = rounded(ROOM_MAX[axis] - selected.size);
    input.value = rounded(selected.position[axis]);
  }
  sizeInput.value = rounded(selected.size);
}

function rounded(value) {
  return Number(value.toFixed(2));
}

function updateMaterial() {
  const row = objectList.querySelector('[data-id="' + selected.id + '"]');
  row.querySelector(".object-shape").style.backgroundColor = selected.color;
  row.querySelector(".object-light").hidden = selected.emission === 0;
  sceneDirty = true;
  invalidate(true);
}

for (const { key, input, output } of sliders) {
  input.addEventListener("input", () => {
    selected[key] = input.valueAsNumber;
    output.value = input.value + "%";
    updateMaterial();
  });
}

colorInput.addEventListener("input", () => {
  selected.color = colorInput.value;
  byId("color-value").value = "RGB " + rgbFromHex(selected.color).join(", ");
  updateMaterial();
});

function constrainPosition(object) {
  object.position = object.position.map((value, axis) =>
    clamp(value, ROOM_MIN[axis] + object.size, ROOM_MAX[axis] - object.size)
  );
}

function changeTransform(input, axis) {
  if (!selected) return;
  const value = input.valueAsNumber;
  if (Number.isFinite(value)) {
    if (axis === undefined) selected.size = clamp(rounded(value), 0.2, 2.45);
    else selected.position[axis] = rounded(value);
    constrainPosition(selected);
    sceneDirty = true;
    invalidate();
  }
  showProperties();
}

for (const [axis, input] of positionInputs.entries()) {
  input.addEventListener("change", () => changeTransform(input, axis));
}
sizeInput.addEventListener("change", () => changeTransform(sizeInput));

objectList.addEventListener("click", (event) => {
  const button = event.target.closest("button[data-id]");
  if (!button) return;
  selected = objects.find((object) => object.id === Number(button.dataset.id));
  objectList.querySelector('[aria-pressed="true"]')?.setAttribute("aria-pressed", "false");
  button.setAttribute("aria-pressed", "true");
  showProperties();
});

function fitsAt(position, size) {
  const insideRoom = position.every((value, axis) =>
    value >= ROOM_MIN[axis] + size && value <= ROOM_MAX[axis] - size
  );
  if (!insideRoom) return false;
  const distanceToCamera = Math.hypot(...position.map((value, axis) => value - camera.position[axis]));
  if (distanceToCamera < size + 0.35) return false;
  return !objects.some((object) =>
    position.every((value, axis) => Math.abs(value - object.position[axis]) < size + object.size + 0.05)
  );
}

function openPosition(size) {
  const [x, , z] = camera.position;
  const y = Math.max(size, camera.position[1] - 0.8);
  const sin = Math.sin(camera.yaw);
  const cos = Math.cos(camera.yaw);
  for (const distance of [2.6, 3.6, 1.8, 4.6]) {
    for (const sideways of [0, 1.1, -1.1, 2.2, -2.2]) {
      const position = [x + distance * sin + sideways * cos, y, z - distance * cos + sideways * sin].map(rounded);
      if (fitsAt(position, size)) return position;
    }
  }

  for (let y = size + 0.05; y < ROOM_MAX[1] - size; y += 1.2) {
    for (let z = -4.8; z <= 4.8; z += 1.2) {
      for (let x = -3.6; x <= 3.6; x += 1.2) {
        const position = [x, y, z].map(rounded);
        if (fitsAt(position, size)) return position;
      }
    }
  }
  return null;
}

addButton.addEventListener("click", () => {
  if (objects.length >= MAX_OBJECTS) return;
  const size = 0.55;
  const position = openPosition(size);
  if (!position) {
    setStatus(editorStatus, "Нет свободного места. Переместите или уменьшите один из объектов.");
    return;
  }
  selected = createObject(byId("object-type").value, position, size);
  objects.push(selected);
  setStatus(editorStatus);
  renderObjectList();
  objectList.querySelector('[aria-pressed="true"]').scrollIntoView({ block: "nearest" });
  showProperties();
  sceneDirty = true;
  invalidate();
});

byId("remove-object").addEventListener("click", () => {
  const index = objects.indexOf(selected);
  objects.splice(index, 1);
  selected = objects[Math.min(index, objects.length - 1)];
  setStatus(editorStatus);
  renderObjectList();
  showProperties();
  (objectList.querySelector('[aria-pressed="true"]') || addButton).focus();
  sceneDirty = true;
  invalidate();
});

function setProjection(isPanorama) {
  panorama = isPanorama;
  byId("perspective").setAttribute("aria-pressed", String(!panorama));
  byId("panorama").setAttribute("aria-pressed", String(panorama));
  invalidate();
}

byId("perspective").addEventListener("click", () => setProjection(false));
byId("panorama").addEventListener("click", () => setProjection(true));
byId("reset-camera").addEventListener("click", () => {
  camera = { ...START_CAMERA, position: [...START_CAMERA.position] };
  invalidate();
});

function hasPointerLock() {
  return document.pointerLockElement === canvas;
}

function pointerError() {
  if (!hasPointerLock() && renderer) {
    setStatus(inputStatus, "Браузер не захватил мышь. Нажмите на сцену, чтобы повторить.");
  }
}

function togglePointer() {
  if (!renderer) return;
  if (hasPointerLock()) {
    document.exitPointerLock();
    return;
  }
  setStatus(inputStatus);
  if (!canvas.requestPointerLock) {
    setStatus(inputStatus, "В этом браузере захват мыши недоступен.");
    return;
  }
  try {
    canvas.requestPointerLock()?.catch(pointerError);
  } catch {
    pointerError();
  }
}

captureButton.addEventListener("click", togglePointer);
canvas.addEventListener("click", () => { if (!hasPointerLock()) togglePointer(); });
canvas.addEventListener("keydown", (event) => {
  if (!hasPointerLock() && event.code === "Enter") togglePointer();
});
document.addEventListener("pointerlockerror", pointerError);
document.addEventListener("pointerlockchange", () => {
  const locked = hasPointerLock();
  if (!locked) keys.clear();
  viewer.classList.toggle("locked", locked);
  captureButton.textContent = locked ? "Освободить мышь" : "Захватить мышь";
  if (locked) {
    canvas.focus({ preventScroll: true });
    setStatus(inputStatus);
  }
});

document.addEventListener("mousemove", (event) => {
  if (!hasPointerLock() || (!event.movementX && !event.movementY)) return;
  camera.yaw = (camera.yaw + event.movementX * 0.0024) % (2 * Math.PI);
  camera.pitch = clamp(camera.pitch - event.movementY * 0.0024, -1.55, 1.55);
  invalidate(true);
});

document.addEventListener("keydown", (event) => {
  if (!hasPointerLock()) return;
  if (event.code === "Escape") {
    document.exitPointerLock();
    return;
  }
  if (!MOVEMENT_KEYS.includes(event.code)) return;
  event.preventDefault();
  keys.add(event.code);
  scheduleFrame();
});
document.addEventListener("keyup", (event) => keys.delete(event.code));
window.addEventListener("blur", () => keys.clear());
document.addEventListener("visibilitychange", () => {
  keys.clear();
  lastFrame = null;
});

function moveCamera(delta) {
  const forward = Number(keys.has("KeyW")) - Number(keys.has("KeyS"));
  const sideways = Number(keys.has("KeyD")) - Number(keys.has("KeyA"));
  if ((!forward && !sideways) || delta === 0) return false;
  const step = (3.25 * delta) / Math.hypot(forward, sideways);
  const sy = Math.sin(camera.yaw);
  const cy = Math.cos(camera.yaw);
  const [x, y, z] = camera.position;
  const nextX = clamp(x + step * (sy * forward + cy * sideways), ROOM_MIN[0] + 0.18, ROOM_MAX[0] - 0.18);
  const nextZ = clamp(z + step * (-cy * forward + sy * sideways), ROOM_MIN[2] + 0.18, ROOM_MAX[2] - 0.18);
  if (nextX === x && nextZ === z) return false;
  camera.position = [nextX, y, nextZ];
  return true;
}

function makeRenderer() {
  const gl = canvas.getContext("webgl2", { alpha: false, antialias: false, depth: false });
  if (!gl) throw new Error("WebGL 2 недоступен. Откройте симулятор в браузере с поддержкой WebGL 2.");

  function compile(kind, source) {
    const shader = gl.createShader(kind);
    gl.shaderSource(shader, source);
    gl.compileShader(shader);
    if (!gl.getShaderParameter(shader, gl.COMPILE_STATUS)) throw new Error(gl.getShaderInfoLog(shader));
    return shader;
  }

  const vertex = compile(gl.VERTEX_SHADER, vertexSource);
  function createProgram(source, names) {
    const program = gl.createProgram();
    const fragment = compile(gl.FRAGMENT_SHADER, source);
    gl.attachShader(program, vertex);
    gl.attachShader(program, fragment);
    gl.linkProgram(program);
    gl.deleteShader(fragment);
    if (!gl.getProgramParameter(program, gl.LINK_STATUS)) throw new Error(gl.getProgramInfoLog(program));
    const uniforms = Object.fromEntries(names.map((name) => [name, gl.getUniformLocation(program, name)]));
    return { program, uniforms };
  }

  const path = createProgram(pathSource, [
    "uCamera", "uCameraBasis", "uResolution", "uPanorama", "uObjectCount", "uGeometry[0]",
    "uMaterial[0]", "uOptics[0]", "uLightCount", "uLights[0]", "uFrame", "uBounceLimit", "uPrevious",
  ]);
  const display = createProgram(displaySource, ["uImage"]);
  gl.deleteShader(vertex);
  gl.bindVertexArray(gl.createVertexArray());
  const format = gl.getExtension("EXT_color_buffer_float") ? gl.RGBA16F : gl.RGBA8;
  const elementType = format === gl.RGBA16F ? gl.HALF_FLOAT : gl.UNSIGNED_BYTE;
  const targets = [0, 1].map(() => ({ texture: gl.createTexture(), buffer: gl.createFramebuffer() }));
  let targetWidth = 0;
  let targetHeight = 0;

  function resize(width, height) {
    if (targetWidth === width && targetHeight === height) return false;
    canvas.width = width;
    canvas.height = height;
    targetWidth = width;
    targetHeight = height;
    gl.viewport(0, 0, width, height);
    for (const { texture, buffer } of targets) {
      gl.bindTexture(gl.TEXTURE_2D, texture);
      gl.texImage2D(gl.TEXTURE_2D, 0, format, width, height, 0, gl.RGBA, elementType, null);
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.NEAREST);
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.NEAREST);
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
      gl.bindFramebuffer(gl.FRAMEBUFFER, buffer);
      gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, texture, 0);
      if (gl.checkFramebufferStatus(gl.FRAMEBUFFER) !== gl.FRAMEBUFFER_COMPLETE) {
        throw new Error("Не удалось подготовить буфер трассировки WebGL 2.");
      }
    }
    return true;
  }

  function uploadScene() {
    const geometry = new Float32Array(4 * MAX_OBJECTS);
    const materials = new Float32Array(4 * MAX_OBJECTS);
    const optics = new Float32Array(3 * MAX_OBJECTS);
    const lights = new Int32Array(MAX_OBJECTS);
    let lightCount = 0;
    for (const [index, object] of objects.entries()) {
      const color = rgbFromHex(object.color).map(linearFromSrgb);
      geometry.set([...object.position, object.size], 4 * index);
      materials.set([...color, object.reflection / 100], 4 * index);
      optics.set([object.type === "box" ? 1 : 0, object.emission * 0.13, object.transparency / 100], 3 * index);
      if (object.emission > 0) lights[lightCount++] = index;
    }

    const u = path.uniforms;
    gl.uniform1i(u.uObjectCount, objects.length);
    gl.uniform4fv(u["uGeometry[0]"], geometry);
    gl.uniform4fv(u["uMaterial[0]"], materials);
    gl.uniform3fv(u["uOptics[0]"], optics);
    gl.uniform1i(u.uLightCount, lightCount);
    gl.uniform1iv(u["uLights[0]"], lights);
  }

  function draw(frame, interactive) {
    const current = targets[frame % 2];
    const previous = targets[(frame + 1) % 2];
    const u = path.uniforms;
    gl.useProgram(path.program);
    if (sceneDirty) {
      uploadScene();
      sceneDirty = false;
    }
    gl.uniform3fv(u.uCamera, camera.position);
    gl.uniformMatrix3fv(u.uCameraBasis, false, cameraBasis());
    gl.uniform2f(u.uResolution, targetWidth, targetHeight);
    gl.uniform1i(u.uPanorama, Number(panorama));
    gl.uniform1i(u.uFrame, frame);
    gl.uniform1i(u.uBounceLimit, interactive ? 4 : 7);
    gl.uniform1i(u.uPrevious, 0);
    gl.activeTexture(gl.TEXTURE0);
    gl.bindTexture(gl.TEXTURE_2D, previous.texture);
    gl.bindFramebuffer(gl.FRAMEBUFFER, current.buffer);
    gl.drawArrays(gl.TRIANGLES, 0, 3);

    gl.bindFramebuffer(gl.FRAMEBUFFER, null);
    gl.useProgram(display.program);
    gl.uniform1i(display.uniforms.uImage, 0);
    gl.bindTexture(gl.TEXTURE_2D, current.texture);
    gl.drawArrays(gl.TRIANGLES, 0, 3);
  }

  return { resize, draw };
}

function drawFrame(now) {
  frameRequest = 0;
  const delta = lastFrame === null ? 0 : Math.min((now - lastFrame) / 1000, 0.05);
  lastFrame = now;
  if (moveCamera(delta)) {
    interactionEnds = now + 140;
    samples = 0;
  }
  const interactive = now < interactionEnds;
  const width = canvas.clientWidth;
  const height = canvas.clientHeight;
  if (width === 0 || height === 0) return;
  const pixelBudget = interactive ? 115000 : 440000;
  const scale = Math.min(1, Math.sqrt(pixelBudget / (width * height)));
  try {
    if (renderer.resize(Math.max(1, Math.round(width * scale)), Math.max(1, Math.round(height * scale)))) {
      samples = 0;
    }
    if (samples < MAX_SAMPLES || interactive) renderer.draw(interactive ? 0 : samples++, interactive);
  } catch (error) {
    showRenderError(error);
    return;
  }

  if (interactive || samples < MAX_SAMPLES || keys.size) scheduleFrame();
  else lastFrame = null;
}

function showRenderError(error) {
  renderer = null;
  viewer.classList.add("failed");
  captureButton.disabled = true;
  console.error(error);
  setStatus(byId("scene-error"), error.message.startsWith("WebGL 2 недоступен")
    ? error.message
    : "Не удалось запустить трассировку WebGL 2. Подробности доступны в консоли браузера.");
}

canvas.addEventListener("webglcontextlost", (event) => {
  event.preventDefault();
  if (hasPointerLock()) document.exitPointerLock();
  if (frameRequest) cancelAnimationFrame(frameRequest);
  frameRequest = 0;
  lastFrame = null;
  renderer = null;
  captureButton.disabled = true;
  viewer.classList.add("failed");
  setStatus(byId("scene-error"), "Контекст WebGL потерян. Ожидание восстановления…");
});
canvas.addEventListener("webglcontextrestored", startRenderer);

function startRenderer() {
  try {
    renderer = makeRenderer();
    sceneDirty = true;
    captureButton.disabled = false;
    viewer.classList.remove("failed");
    setStatus(byId("scene-error"));
    invalidate();
  } catch (error) {
    showRenderError(error);
  }
}

renderObjectList();
showProperties();
new ResizeObserver(() => invalidate()).observe(canvas);
startRenderer();
