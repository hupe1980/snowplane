const one = (selector, root = document) => root.querySelector(selector);
const all = (selector, root = document) => [...root.querySelectorAll(selector)];

const menu = one('#menu');
function showMenu(open) {
  menu.setAttribute('aria-expanded', String(open));
  document.body.classList.toggle('show-menu', open);
}
menu.addEventListener('click', () => showMenu(menu.getAttribute('aria-expanded') !== 'true'));
one('#sidebar').addEventListener('click', () => showMenu(false));
document.addEventListener('click', event => {
  if (!event.target.closest('#menu, #sidebar')) showMenu(false);
});

for (const tab of all('[data-example]')) {
  tab.addEventListener('click', () => {
    for (const other of all('[data-example]')) {
      other.setAttribute('aria-pressed', String(other === tab));
      document.getElementById(other.dataset.example).hidden = other !== tab;
    }
  });
}

// Add a keyboard tab stop only to blocks that scroll horizontally.
const overflow = new ResizeObserver(entries => {
  for (const { target } of entries) {
    if (target.scrollWidth > target.clientWidth) target.tabIndex = 0;
    else target.removeAttribute('tabindex');
  }
});
for (const el of all('article table, pre')) overflow.observe(el);
for (const pre of all('pre')) {
  const block = document.createElement('div');
  block.className = 'snippet';
  pre.before(block);
  block.append(pre);
  const copy = document.createElement('button');
  copy.className = 'copy';
  copy.textContent = 'Copy';
  copy.setAttribute('aria-label', 'Copy code');
  copy.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(pre.textContent.trimEnd());
      copy.textContent = 'Copied';
    } catch {
      const selection = window.getSelection();
      selection.selectAllChildren(pre);
      copy.textContent = 'Selected';
    }
    setTimeout(() => { copy.textContent = 'Copy'; }, 1800);
  });
  block.append(copy);
}

const filter = one('#filter');
filter?.addEventListener('input', () => {
  let matches = 0;
  for (const link of all('.resource-list a')) {
    link.hidden = !link.textContent.toLowerCase().includes(filter.value.trim().toLowerCase());
    if (!link.hidden) matches++;
  }
  one('#no-match').hidden = matches > 0;
});

const activePage = one('.sidenav a[aria-current], .sidenav .parent');
const side = one('.sidenav');
if (activePage && side && activePage.offsetTop > side.clientHeight - 80) {
  side.scrollTop = activePage.offsetTop - side.clientHeight / 2;
}

// Keep compound API names intact for search and wrap at word boundaries.
for (const el of all('.resource-list a, article h1')) {
  const title = el.firstChild;
  if (!title || title.nodeType !== Node.TEXT_NODE) continue;
  const words = title.textContent.split(/(?<=[a-z])(?=[A-Z])/);
  if (words.length < 2) continue;
  const fragment = document.createDocumentFragment();
  for (const word of words) {
    if (fragment.childNodes.length) fragment.append(document.createElement('wbr'));
    fragment.append(word);
  }
  const span = document.createElement('span');
  span.append(fragment);
  title.replaceWith(span);
}

const outline = all('.onpage a[href^="#"]');
if (outline.length) {
  const headings = outline.map(a => document.getElementById(decodeURIComponent(a.hash.slice(1))));
  let current = -1;
  function setActive() {
    const active = Math.max(0, headings.findLastIndex(h => h && h.getBoundingClientRect().top <= 130));
    if (active === current) return;
    outline[current]?.removeAttribute('aria-current');
    outline[active].setAttribute('aria-current', 'location');
    current = active;
  }
  document.addEventListener('scroll', setActive, { passive: true });
  setActive();
}

const dialog = one('#search');
const query = one('#query');
const results = one('#results');
const count = one('#count');
let index;
function search() {
  results.replaceChildren();
  if (!index) return;
  const term = query.value.toLowerCase().trim();
  const tokens = term.split(/\s+/);
  const matches = index.filter(entry => tokens.every(t => entry.text.includes(t)))
    .map(entry => ({ ...entry, score: entry.key === term ? 4 : entry.key.startsWith(term) ? 3 :
      entry.key.includes(term) ? 2 : entry.description.toLowerCase().includes(term) ? 1 : 0 }))
    .sort((a, b) => b.score - a.score);
  count.textContent = term ? matches.length + ' matching pages' : 'Documentation';
  for (const entry of matches.slice(0, 30)) {
    const link = document.createElement('a');
    link.href = entry.url;
    link.textContent = entry.title;
    const desc = document.createElement('small');
    desc.textContent = entry.description;
    link.append(desc);
    results.append(link);
  }
  if (!matches.length) count.textContent = 'No results. Try a resource name or a shorter phrase.';
  results.scrollTop = 0;
}
async function openSearch() {
  showMenu(false);
  if (!dialog.open) dialog.showModal();
  query.select();
  if (!index) {
    count.textContent = 'Loading documentation…';
    try {
      const res = await fetch(document.body.dataset.search);
      if (!res.ok) throw new Error();
      const pages = await res.json();
      index = pages.filter(p => p.title && p.description && !p.title.startsWith('Snowplane |'))
        .map(p => ({ ...p, key: p.title.toLowerCase(), text: [p.title, p.description, p.body].join(' ').toLowerCase() }));
    } catch {
      count.textContent = 'Search is unavailable. Use the documentation links to browse.';
    }
  }
  search();
}
one('#open-search').addEventListener('click', openSearch);
query.addEventListener('input', search);
dialog.addEventListener('click', event => { if (event.target === dialog) dialog.close(); });
document.addEventListener('keydown', event => {
  if (event.key === 'Escape') showMenu(false);
  if ((event.key === '/' && !event.target.matches('input,textarea')) ||
      ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k')) {
    event.preventDefault();
    openSearch();
  } else if (dialog.open && event.key === 'Enter' && event.target === query) {
    event.preventDefault();
    results.firstElementChild?.click();
  } else if (dialog.open && ['ArrowDown', 'ArrowUp'].includes(event.key)) {
    event.preventDefault();
    const links = [query, ...all('a', results)];
    const next = links.indexOf(document.activeElement) + (event.key === 'ArrowDown' ? 1 : -1);
    links[(next + links.length) % links.length].focus();
  }
});
