import { palette } from './thread.js';

// Cloth draws a woven cloth, thread by thread. Its lengthwise threads (the warp)
// are all of one color. Each crosswise thread (a row) has the yarn it is given.
// Letters appear where the warp lies on top, as in damask.
//
// Eight threads make a satin: each warp thread is caught at one crossing in
// eight, three further along on every row, so that no diagonal shows.

const BARE = 255; // no thread in this row
const MARGIN = 16; // room for the cloth to move beyond its box, in CSS pixels
const GRAIN = 12; // distance between the points of the swell

const vertex = `#version 300 es
void main() { gl_Position = vec4(vec2(gl_VertexID & 1, gl_VertexID >> 1) * 4. - 1., 0, 1); }`;

const fragment = `#version 300 es
precision highp float;
uniform vec2 size, cell, inset;
uniform vec2 pick;
uniform float time, scale, breath;
uniform vec3 yarns[8], warp, light, shade;
uniform sampler2D letters, rows, swell;
out vec4 color;

float line(float distance, float width) { return clamp(width / 2. - distance + .5, 0., 1.); }

void main() {
  vec2 count = vec2(textureSize(letters, 0));
  vec2 at = vec2(gl_FragCoord.x, size.y - gl_FragCoord.y) - inset;
  vec2 whole = count * cell, uv = at / whole, e = 1. / vec2(textureSize(swell, 0));
  vec2 slope = vec2(
    texture(swell, uv + vec2(e.x, 0)).r - texture(swell, uv - vec2(e.x, 0)).r,
    texture(swell, uv + vec2(0, e.y)).r - texture(swell, uv - vec2(0, e.y)).r);
  vec2 far = at / scale;
  slope += breath * vec2(cos(far.x * .009 + far.y * .004 - time * .7), .6 * sin(far.y * .013 - far.x * .005 + time * .5));
  at -= slope * 9. * scale;
  // Each row turns back at the edge, and every other loop stands out a little.
  float loop = (int(floor(at.y / cell.y)) & 1) == 0 ? 0. : 1.3 * scale;
  if (at.x < -loop || at.y < 0. || any(greaterThanEqual(at, whole))) { color = vec4(0); return; }
  bool edge = at.x < 0.;
  at.x = max(at.x, 0.);

  vec2 crossing = at / cell, f = fract(crossing);
  ivec2 i = ivec2(crossing);
  int yarn = int(texelFetch(rows, ivec2(i.y, 0), 0).r * 255. + .5);
  bool bare = yarn == ${BARE} || (i.y == int(pick.x) && uv.x > pick.y);
  bool caught = (i.x + 3 * i.y) % 8 == 0;
  bool letter = texelFetch(letters, i, 0).r > .5, over = letter != caught && !edge;

  float w = line(abs(f.x - .5) * cell.x, cell.x - .6 * scale);
  float t = bare ? 0. : line(abs(f.y - .5) * cell.y, cell.y - .7 * scale);
  if (caught && !bare && !letter) w *= line(abs(f.y - .5) * cell.y, cell.y - 1.2 * scale);
  // Threads are round, and dip where they go under another.
  float dip = abs(mod(float(i.x + 3 * i.y) + f.x - .5 + 4., 8.) - 4.);
  vec3 weft = bare ? warp : yarns[yarn * 2 + int(fract((crossing.x * .5 + f.y * 1.2) * .5) > .5)];
  weft = mix(weft, shade, .22 * pow(abs(f.y - .5) * 2., 2.) + .2 * (1. - smoothstep(.4, 1.3, dip)));
  vec3 up = mix(warp, shade, .1 * pow(abs(f.x - .5) * 2., 2.));

  vec4 under, top;
  if (bare) { under = vec4(0); top = edge ? vec4(0) : vec4(up, 1) * w * .7; }
  else if (over) { under = vec4(weft, 1) * t; top = vec4(up, 1) * w; }
  else { under = vec4(0); top = vec4(weft, 1) * t; }
  color = top + under * (1. - top.a);

  float lit = dot(slope, vec2(-.75, -.65));
  color.rgb = mix(color.rgb, (lit > 0. ? light : shade) * color.a, clamp(abs(lit) * .38, 0., .5));
}`;

const rgb = (hex) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255);

// Browsers that protect their visitors against tracking may return something else
// than what was drawn. A little noise does no harm, but without the picture the
// letters cannot be found.
function readable() {
  const c = new OffscreenCanvas(16, 16).getContext('2d');
  c.fillRect(0, 0, 8, 16);
  const { data } = c.getImageData(0, 0, 16, 16);
  for (let i = 0; i < 256; i++) if (data[4 * i + 3] > 127 !== i % 16 < 8) return false;
  return true;
}

export class Cloth {
  // write(context, width, height) draws the letters, in CSS pixels.
  constructor(canvas, { yarns, write, warp = palette.paper, light = palette.paper, shade = palette.night }) {
    const gl = canvas.getContext('webgl2', { antialias: false, powerPreference: 'low-power' });
    if (!gl || !readable()) throw new Error('This browser cannot weave');
    const program = gl.createProgram();
    for (const [type, source] of [[gl.VERTEX_SHADER, vertex], [gl.FRAGMENT_SHADER, fragment]]) {
      const shader = gl.createShader(type);
      gl.shaderSource(shader, source);
      gl.compileShader(shader);
      gl.attachShader(program, shader);
    }
    gl.linkProgram(program);
    if (!gl.getProgramParameter(program, gl.LINK_STATUS)) throw new Error(gl.getProgramInfoLog(program));
    gl.useProgram(program);
    Object.assign(this, { canvas, gl, write, time: 0, breath: 0.05, pick: [-1, 1], turn: 0 });
    this.at = (name) => gl.getUniformLocation(program, name);
    gl.uniform3fv(this.at('yarns'), yarns.flat().flatMap(rgb));
    for (const [name, hex] of Object.entries({ warp, light, shade })) gl.uniform3fv(this.at(name), rgb(hex));
    this.textures = ['letters', 'rows', 'swell'].map((name, unit) => {
      gl.uniform1i(this.at(name), unit);
      return gl.createTexture();
    });
    gl.pixelStorei(gl.UNPACK_ALIGNMENT, 1);
  }

  upload(unit, inner, width, height, format, type, data, filter) {
    const gl = this.gl;
    gl.activeTexture(gl.TEXTURE0 + unit);
    gl.bindTexture(gl.TEXTURE_2D, this.textures[unit]);
    gl.texImage2D(gl.TEXTURE_2D, 0, inner, width, height, 0, format, type, data);
    for (const p of [gl.TEXTURE_MIN_FILTER, gl.TEXTURE_MAG_FILTER]) gl.texParameteri(gl.TEXTURE_2D, p, filter);
    for (const p of [gl.TEXTURE_WRAP_S, gl.TEXTURE_WRAP_T]) gl.texParameteri(gl.TEXTURE_2D, p, gl.CLAMP_TO_EDGE);
  }

  layout(width, height, scale) {
    const gl = this.gl;
    const fine = width < 640;
    this.scale = scale;
    this.cell = (fine ? [2, 3] : [3, 4]).map((n) => Math.max(1, Math.round(n * scale)));
    const inside = [(width - MARGIN) * scale, (height - 2 * MARGIN) * scale];
    this.columns = Math.ceil(inside[0] / this.cell[0]);
    const count = Math.floor(inside[1] / this.cell[1]);
    const old = this.rows;
    if (count !== old?.length) {
      this.rows = new Uint8Array(count).fill(BARE);
      if (old) for (let i = 0; i < count; i++) this.rows[i] = old[i % old.length];
    }
    gl.viewport(0, 0, this.canvas.width, this.canvas.height);
    gl.uniform2f(this.at('size'), this.canvas.width, this.canvas.height);
    gl.uniform2f(this.at('cell'), ...this.cell);
    gl.uniform2f(this.at('inset'), MARGIN * scale, MARGIN * scale);
    gl.uniform1f(this.at('scale'), scale);
    this.spell();
    this.swell = {
      width: Math.ceil(inside[0] / scale / GRAIN) + 2,
      height: Math.ceil(inside[1] / scale / GRAIN) + 2,
    };
    this.now = new Float32Array(this.swell.width * this.swell.height);
    this.last = new Float32Array(this.now.length);
    this.changed = true;
  }

  // spell finds out at which crossings the letters are.
  spell() {
    const gl = this.gl;
    const [w, h] = this.cell;
    const width = this.columns * w;
    const height = this.rows.length * h;
    const c = new OffscreenCanvas(width, height).getContext('2d', { willReadFrequently: true });
    c.scale(this.scale, this.scale);
    this.write(c, width / this.scale, height / this.scale);
    const ink = c.getImageData(0, 0, width, height).data;
    const letters = new Uint8Array(this.columns * this.rows.length);
    for (let y = 0; y < this.rows.length; y++) {
      for (let x = 0; x < this.columns; x++) {
        let sum = 0;
        for (let j = 0; j < h; j++) for (let i = 0; i < w; i++) sum += ink[4 * ((y * h + j) * width + x * w + i) + 3];
        letters[y * this.columns + x] = sum > 127 * w * h ? 255 : 0;
      }
    }
    this.upload(0, gl.R8, this.columns, this.rows.length, gl.RED, gl.UNSIGNED_BYTE, letters, gl.NEAREST);
  }

  // top is where the middle of a row is, from the top of the cloth.
  top(row) {
    return ((row + 0.5) * this.cell[1]) / this.scale;
  }

  // weave puts a yarn into a row, or nothing if yarn is null.
  weave(row, yarn) {
    this.rows[row] = yarn ?? BARE;
    this.changed = true;
  }

  // push presses on the cloth at a place, in CSS pixels from its corner.
  push(x, y, force, reach = 40) {
    const { width, height } = this.swell;
    const n = Math.ceil(reach / GRAIN);
    const cx = Math.round(x / GRAIN);
    const cy = Math.round(y / GRAIN);
    for (let j = Math.max(1, cy - n); j <= Math.min(height - 2, cy + n); j++) {
      for (let i = Math.max(1, cx - n); i <= Math.min(width - 2, cx + n); i++) {
        const d = Math.hypot(i * GRAIN - x, j * GRAIN - y) / reach;
        if (d < 1) this.now[j * width + i] += force * (1 - d * d) ** 2;
      }
    }
  }

  tick() {
    this.time += 1 / 120;
    if ((this.turn ^= 1)) return;
    const { width, height } = this.swell;
    const { now, last } = this;
    for (let y = 1; y < height - 1; y++) {
      for (let i = y * width + 1; i < (y + 1) * width - 1; i++) {
        const around = now[i - 1] + now[i + 1] + now[i - width] + now[i + width];
        last[i] = (2 * now[i] - last[i] + (around - 4 * now[i]) * 0.24) * 0.972;
      }
    }
    this.now = last;
    this.last = now;
  }

  draw() {
    const gl = this.gl;
    if (this.changed) this.upload(1, gl.R8, this.rows.length, 1, gl.RED, gl.UNSIGNED_BYTE, this.rows, gl.NEAREST);
    this.changed = false;
    this.upload(2, gl.R16F, this.swell.width, this.swell.height, gl.RED, gl.FLOAT, this.now, gl.LINEAR);
    gl.uniform2f(this.at('pick'), ...this.pick);
    gl.uniform1f(this.at('time'), this.time);
    gl.uniform1f(this.at('breath'), this.breath);
    gl.clear(gl.COLOR_BUFFER_BIT);
    gl.drawArrays(gl.TRIANGLES, 0, 3);
  }
}
