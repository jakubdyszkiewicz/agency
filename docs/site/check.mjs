import { readFile, readdir, stat } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
const root = fileURLToPath(new URL('../../internal/docsite/dist/', import.meta.url));
const files = (await readdir(root)).filter(f=>f.endsWith('.html'));
const errors = [];
let count = 0;
for (const file of files) {
  const html = await readFile(path.join(root,file),'utf8');
  for (const match of html.matchAll(/(?:href|src)="([^"]+)"/g)) {
    const href = match[1].replaceAll('&amp;','&');
    if (/^(?:[a-z]+:|\/\/)/i.test(href)) continue;
    const [target, fragment] = href.split('#');
    const absolute = path.resolve(root,target || file);
    count++;
    try {
      await stat(absolute);
      if (fragment && !fragment.startsWith('/') && absolute.endsWith('.html')) {
        const content = await readFile(absolute,'utf8');
        if (!content.includes(`id="${decodeURIComponent(fragment)}"`)) errors.push(`${file}: missing anchor ${href}`);
      }
    } catch { errors.push(`${file}: missing target ${href}`); }
  }
}
if (errors.length) { console.error(errors.join('\n')); process.exitCode = 1; }
else console.log(`Checked ${count} local links/assets across ${files.length} pages.`);
