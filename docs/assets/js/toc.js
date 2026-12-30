// toc marks the part of the page that is being read, and opens the table of
// contents where it stands beside the text.
export function toc(box) {
  const wide = matchMedia('(min-width: 1240px)');
  const fit = () => { box.open = wide.matches; };
  wide.addEventListener('change', fit);
  fit();

  const links = [...box.querySelectorAll('a')];
  const headings = links.map((link) => document.getElementById(decodeURIComponent(link.hash.slice(1))));
  let asked = false;
  function mark() {
    asked = false;
    const { scrollTop, scrollHeight, clientHeight } = document.documentElement;
    let at = headings.findLastIndex((h) => h.getBoundingClientRect().top < 140);
    // The last parts of a page may be too short to get to its top.
    if (scrollTop + clientHeight >= scrollHeight - 2 && scrollTop > 0) at = headings.findLastIndex((h) => h.getBoundingClientRect().top < clientHeight);
    links.forEach((link, n) => (n === at ? link.setAttribute('aria-current', 'location') : link.removeAttribute('aria-current')));
  }
  addEventListener('scroll', () => {
    if (!asked) requestAnimationFrame(mark);
    asked = true;
  }, { passive: true });
  mark();
}
