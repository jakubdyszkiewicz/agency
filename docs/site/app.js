const dialog = document.querySelector('#search-dialog');
const input = document.querySelector('#search-input');
const results = document.querySelector('#search-results');
let index;
async function openSearch() {
  dialog.showModal(); input.focus();
  try { index ??= await fetch('search.json').then(r => { if (!r.ok) throw Error(); return r.json(); }); if (input.value) input.dispatchEvent(new Event('input')); }
  catch { results.textContent = 'Search is unavailable. Use the navigation to browse.'; }
}
document.querySelector('#search-open').addEventListener('click', openSearch);
document.addEventListener('keydown', event => {
  if (event.key === 'Escape' && dialog.open) { event.preventDefault(); dialog.close(); return; }
  if (event.key === '/' && !['INPUT','TEXTAREA'].includes(document.activeElement.tagName) && !event.ctrlKey && !event.metaKey) { event.preventDefault(); if (!dialog.open) openSearch(); }
});
input.addEventListener('input', () => {
  results.replaceChildren();
  const terms = input.value.toLowerCase().trim().split(/\s+/).filter(Boolean);
  if (!terms.length) { results.textContent = 'Type to search all documentation.'; return; }
  const hits = (index ?? []).filter(p => terms.every(t => `${p.title} ${p.text}`.toLowerCase().includes(t))).sort((a,b) => Number(terms.some(t=>b.title.toLowerCase().includes(t))) - Number(terms.some(t=>a.title.toLowerCase().includes(t))));
  for (const page of hits) {
    const link = document.createElement('a'); link.href = page.url;
    const title = document.createElement('strong'); title.textContent = page.title;
    const snippet = document.createElement('small');
    const offset = Math.max(0, page.text.toLowerCase().indexOf(terms[0]) - 50);
    snippet.textContent = page.text.slice(offset, offset + 170).replace(/\s+/g, ' ') + '…';
    link.append(title,snippet); results.append(link);
  }
  if (!hits.length) results.textContent = 'No matching pages.';
});
document.querySelector('#menu').addEventListener('click', event => {
  const open = document.querySelector('#navigation').classList.toggle('open');
  event.currentTarget.setAttribute('aria-expanded', String(open));
});
for (const pre of document.querySelectorAll('pre')) {
  const button = document.createElement('button'); button.className = 'copy'; button.textContent = 'Copy';
  button.addEventListener('click', async () => {
    try { await navigator.clipboard.writeText(pre.querySelector('code').textContent); button.textContent = 'Copied'; }
    catch { const range = document.createRange(); range.selectNodeContents(pre.querySelector('code')); const selection = window.getSelection(); selection.removeAllRanges(); selection.addRange(range); button.textContent = 'Selected — copy text'; }
    setTimeout(()=>button.textContent='Copy',1800);
  });
  pre.prepend(button);
}
