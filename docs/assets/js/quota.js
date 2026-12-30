// The windows of time that the form offers.
const windows = {
  '1s': { seconds: 1, one: 'second' },
  '1m': { seconds: 60, one: 'minute' },
  '1h': { seconds: 3600, one: 'hour' },
  '24h': { seconds: 86400, one: 'day' },
};

// quota divides what a provider allows into a burst and a steady rate. In any
// window, Loom lets at most requests + burst pass, so their sum is what each
// process may use. It returns null if that is less than two.
export function quota(limit, per, processes, peaks) {
  const all = Math.floor(limit / Math.max(1, processes));
  if (!(all >= 2)) return null;
  const burst = Math.min(all - 1, Math.max(1, Math.round((all * peaks) / 100)));
  return { requests: all - burst, per, burst };
}

const number = new Intl.NumberFormat('en-US', { maximumFractionDigits: 0 });
const short = new Intl.NumberFormat('en-US', { maximumSignificantDigits: 3 });

// every says how long it takes until one more request may pass.
export function every({ requests, per }) {
  const seconds = windows[per].seconds / requests;
  if (seconds < 0.001) return `${number.format(1 / seconds)} each second`;
  if (seconds < 1) return `one every ${short.format(seconds * 1000)} milliseconds`;
  if (seconds < 120) return seconds === 1 ? 'one every second' : `one every ${short.format(seconds)} seconds`;
  if (seconds < 7200) return `one every ${short.format(seconds / 60)} minutes`;
  return `one every ${short.format(seconds / 3600)} hours`;
}

// calculator connects the form with the figure below it.
export function calculator(figure) {
  const form = figure.querySelector('form');
  const say = (name, text) => { figure.querySelector(`[data-say=${name}]`).textContent = text; };
  const bursts = [...figure.querySelectorAll('.burst')];
  const steady = [...figure.querySelectorAll('.steady')];
  const top = 2;
  const bottom = 152;

  function show() {
    const { limit, per, processes, peaks } = Object.fromEntries(new FormData(form));
    const q = quota(Number(limit), per, Number(processes), Number(peaks));
    const window = windows[per].one;
    const all = q ? q.requests + q.burst : 1;
    const edge = bottom - ((bottom - top) * (q?.burst ?? 0)) / all;
    bursts.forEach((line) => line.setAttribute('y2', edge));
    steady.forEach((line, n) => {
      line.setAttribute('y1', edge);
      line.setAttribute('y2', edge - ((edge - top) * (q ? n : 0)) / (steady.length - 1));
    });
    if (!q) {
      say('burst', 'nothing to divide');
      say('steady', 'nothing to divide');
      say('json', '');
      say('sum', 'Each process needs at least two requests. Take a longer time, such as a minute in place of a second, or fewer processes.');
      return;
    }
    say('burst', q.burst === 1 ? 'one request at a time' : `${number.format(q.burst)} requests at once, after a quiet time`);
    say('steady', `then ${every(q)}, ${number.format(q.requests)} in ${window === 'hour' ? 'an' : 'a'} ${window}`);
    say('json', `"rate_limit": {"requests": ${q.requests}, "per": "${q.per}", "burst": ${q.burst}}`);
    say('sum', `One ${window} from left to right. The two parts together never exceed ${number.format(all)}, the dashed line.${processes > 1 ? ` That is what each of the ${number.format(processes)} processes may use.` : ''}`);
  }
  form.addEventListener('input', show);
  form.addEventListener('submit', (e) => e.preventDefault());
  show(); // the browser may have kept what was entered before
}
