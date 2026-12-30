import { excerpt, find } from './find.js';

function element(name, ...inside) {
  const e = document.createElement(name);
  e.append(...inside);
  return e;
}

const marked = (text, query, length) => excerpt(text, query, length).map((piece) => (piece.hit ? element('mark', piece.text) : piece.text));

// search opens the dialog for "/", Ctrl+K and the buttons that ask for it. What
// it looks through is fetched when it opens for the first time.
export function search(dialog, say) {
  const input = dialog.querySelector('input');
  const list = dialog.querySelector('ul');
  const hint = dialog.querySelector('.hint');
  let pages;
  let timer;

  function show() {
    const query = input.value.trim();
    const places = pages ? find(pages, query) : [];
    list.replaceChildren(...places.map(({ page, part, url }) => {
      const link = element('a', element('b', ...marked(part.h ?? page.n, query, 200)), element('span', ...(part.h ? [`${page.n}. `] : []), ...marked(part.t, query)));
      link.href = url;
      return element('li', link);
    }));
    const said = !query || !pages ? '' : places.length ? `${places.length} ${places.length === 1 ? 'result' : 'results'}` : 'Nothing has all of these words. Try fewer, or another one.';
    hint.textContent = places.length ? '' : said;
    clearTimeout(timer);
    timer = setTimeout(() => say(said), 500);
  }

  async function open() {
    if (dialog.open) return;
    dialog.showModal();
    input.select();
    if (pages) return;
    try {
      const answer = await fetch(dialog.dataset.index);
      if (!answer.ok) throw new Error(answer.status);
      pages = await answer.json();
      show();
    } catch {
      hint.textContent = 'The search could not be loaded. Close it and try again.';
    }
  }

  input.addEventListener('input', show);
  dialog.addEventListener('keydown', (e) => {
    const links = [...list.querySelectorAll('a')];
    const at = links.indexOf(document.activeElement);
    if (e.key === 'Enter' && e.target === input && links.length && !e.isComposing) {
      e.preventDefault();
      links[0].click();
    } else if (e.key === 'Escape' && !e.isComposing) {
      e.preventDefault(); // it would only empty the field
      dialog.close();
    } else if (e.key === 'ArrowDown' && links[at + 1]) {
      e.preventDefault();
      links[at + 1].focus();
    } else if (e.key === 'ArrowUp' && at >= 0) {
      e.preventDefault();
      (links[at - 1] ?? input).focus();
    }
  });
  // A click beside the dialog closes it, and so does a result on the same page.
  dialog.addEventListener('click', (e) => {
    if (e.target === dialog || e.target.closest('button, a')) dialog.close();
  });
  document.addEventListener('keydown', (e) => {
    const slash = e.key === '/' && !e.ctrlKey && !e.metaKey && !e.altKey && !e.target.closest('input, textarea, select');
    if (slash || (e.key.toLowerCase() === 'k' && (e.ctrlKey || e.metaKey) && !e.shiftKey)) {
      e.preventDefault();
      open();
    }
  });
  document.querySelectorAll('[data-search]').forEach((button) => button.addEventListener('click', open));
}
