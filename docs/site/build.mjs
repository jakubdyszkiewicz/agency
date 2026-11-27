import { readFile, writeFile, mkdir, cp, rm } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import { marked } from 'marked';
import YAML from 'yaml';

const root = fileURLToPath(new URL('../../', import.meta.url));
// The agency binary embeds this directory and serves it at /docs/.
const out = path.join(root, 'internal/docsite/dist');
await rm(out, { recursive: true, force: true });
await mkdir(out, { recursive: true });
await writeFile(path.join(out, '.gitkeep'), '');
const pages = [
  ['index', 'Overview', 'Start'], ['quickstart', 'Quickstart', 'Start'],
  ['features', 'Features & concepts', 'Start'], ['workflows', 'Workflow guide', 'Guides'],
  ['project-leads', 'Project leads', 'Guides'], ['pull-requests', 'Pull request stages', 'Guides'], ['ticket-traces', 'Ticket traces', 'Guides'], ['operations', 'Operations', 'Guides'], ['examples', 'Examples', 'Guides'],
  ['project-yaml', 'Project YAML', 'Reference'], ['cli', 'CLI commands', 'Reference'],
  ['environment', 'Environment variables', 'Reference'], ['api', 'HTTP API / OpenAPI', 'Reference'],
  ['development', 'Development', 'Contribute'],
  ['dev-stack', 'Compose environment', 'Contribute', 'dev/README.md'],
  ['browser-tests', 'Board browser tests', 'Contribute', 'plugins/paseo-agency-ui/e2e/README.md'],
  ['agent-e2e-tests', 'Real-agent E2E tests', 'Contribute', 'e2e/README.md'],
  ['paseo-sdk', 'Go Paseo SDK', 'Contribute', 'paseo-go-sdk/README.md'],
  ['ideas', 'Ideas', 'Contribute', 'IDEAS.md'],
];
const escape = s => String(s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const slug = s => s.toLowerCase().replace(/<[^>]*>/g, '').replace(/[^\p{L}\p{N}_\s-]/gu, '').trim().replace(/\s+/g, '-');
const sourceMap = new Map(pages.map(([id,,, src]) => [src ?? `docs/${id}.md`, `${id}.html`]));
sourceMap.set('openapi/openapi.yaml', 'openapi.yaml');
const specText = await readFile(path.join(root, 'openapi/openapi.yaml'), 'utf8');
const spec = YAML.parse(specText);
const operations = Object.entries(spec.paths).flatMap(([route, item]) => Object.entries(item).filter(([verb]) => ['get','post','put','patch','delete','head','options'].includes(verb)).map(([verb, op]) => ({route, verb, ...op})));
const api = await readFile(path.join(root, 'docs/api.md'), 'utf8') + `\n\n## Endpoint index

| Method | Path | Operation | Success |
| --- | --- | --- | --- |
${operations.map(op => `| \`${op.verb.toUpperCase()}\` | \`${op.route}\` | [${op.operationId}](api-reference.html#/default/${op.operationId}) | ${Object.keys(op.responses).filter(s=>/^2/.test(s)).join(', ')} |`).join('\n')}

## Schemas

The explorer's Schemas section describes all ${Object.keys(spec.components.schemas).length} component models, including project configuration, tickets, dispatch, verification, reviews, approvals, attachments, lead sessions, questions, and messages. Expand a model or operation to inspect types, required fields, enums, and nested references.
`;
const search = [];
for (const [id, title, group, src] of pages) {
  const source = src ?? `docs/${id}.md`;
  const md = id === 'api' ? api : await readFile(path.join(root, source), 'utf8');
  const toc = [], seen = new Map();
  const renderer = new marked.Renderer();
  renderer.heading = function({ tokens, depth }) {
    const text = this.parser.parseInline(tokens);
    const base = slug(text), n = seen.get(base) ?? 0;
    seen.set(base, n + 1);
    const anchor = base + (n ? `-${n}` : '');
    if (depth === 2) toc.push({text: text.replace(/<[^>]*>/g,''), anchor});
    return `<h${depth} id="${anchor}">${text}<a class="permalink" href="#${anchor}" aria-label="Link to section">#</a></h${depth}>`;
  };
  renderer.link = function({href, title, tokens}) {
    if (!/^(?:[a-z]+:|#|\/)/i.test(href)) {
      const [filename, hash] = href.split('#');
      const target = path.posix.normalize(path.posix.join(path.posix.dirname(source), filename));
      href = (sourceMap.get(target) ?? target.replace(/^docs\//, '')) + (hash ? `#${hash}` : '');
    }
    return `<a href="${escape(href)}"${title ? ` title="${escape(title)}"` : ''}>${this.parser.parseInline(tokens)}</a>`;
  };
  const html = marked.parse(md, {renderer});
  search.push({title, url:`${id}.html`, text:md.replace(/<!--.*?-->/gs,'').replace(/[#*`|]/g,'')});
  let previous;
  const nav = pages.map(([pid, label, category]) => {
    const heading = category !== previous ? `<div class="nav-group">${category}</div>` : '';
    previous = category;
    return `${heading}<a ${pid === id ? 'aria-current="page"' : ''} href="${pid}.html">${escape(label)}</a>`;
  }).join('');
  await writeFile(path.join(out, `${id}.html`), `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="description" content="Agency documentation: workflows, Project YAML, CLI, environment variables, and OpenAPI."><title>${escape(title)} · Agency docs</title><link rel="stylesheet" href="style.css"><script src="app.js" defer></script></head>
<body><a class="skip" href="#content">Skip to content</a><header><a class="brand" href="index.html"><span class="logo">a</span> agency <span class="badge">DOCS</span></a><div class="header-note">Agentic Workflow</div><button id="menu" aria-expanded="false" aria-controls="navigation">Menu</button><button id="search-open">Search docs <kbd>/</kbd></button></header>
<div class="layout"><nav id="navigation" aria-label="Main navigation">${nav}<div class="nav-footer">Agency / v1<br>Define. Dispatch. Verify.</div></nav><main id="content"><div class="eyebrow">${group} <span>/</span> ${escape(title)}</div><article>${html}</article><footer>Agency documentation · Built from the project source</footer></main><aside aria-label="On this page"><div class="nav-group">On this page</div>${toc.map(t=>`<a href="#${t.anchor}">${escape(t.text)}</a>`).join('')}</aside></div>
<dialog id="search-dialog"><form method="dialog"><label for="search-input">Search documentation</label><button aria-label="Close search">Esc</button></form><input id="search-input" type="search" placeholder="Search commands, settings, concepts…" autocomplete="off"><div id="search-results" aria-live="polite">Type to search all documentation.</div></dialog></body></html>`);
}
await writeFile(path.join(out, 'search.json'), JSON.stringify(search));
await writeFile(path.join(out, 'openapi.yaml'), specText);
await writeFile(path.join(out, 'openapi.json'), JSON.stringify(spec));
await cp(path.join(root, 'docs/diagrams'), path.join(out, 'diagrams'), {recursive:true});
await cp(path.join(root, 'examples'), path.join(out, 'examples'), {recursive:true, filter: p => !p.includes('node_modules')});
for (const asset of ['style.css','app.js']) await cp(path.join(root,'docs/site',asset), path.join(out,asset));
await mkdir(path.join(out,'swagger'),{recursive:true});
for (const asset of ['swagger-ui.css','swagger-ui-bundle.js']) await cp(path.join(root,'docs/node_modules/swagger-ui-dist',asset),path.join(out,'swagger',asset));
await writeFile(path.join(out,'api-reference.html'), `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>API explorer · Agency</title><link rel="stylesheet" href="swagger/swagger-ui.css"><style>body{margin:0}header{background:#152923;padding:18px 30px;color:white;font:15px system-ui}header a{color:#bfe8b9;margin-right:24px}.swagger-ui .topbar{display:none}</style></head><body><header><a href="api.html">← Agency documentation</a>API reference · read only · <a href="openapi.yaml">Download OAS</a></header><div id="swagger-ui"></div><script src="swagger/swagger-ui-bundle.js"></script><script>SwaggerUIBundle({url:'openapi.json',dom_id:'#swagger-ui',deepLinking:true,supportedSubmitMethods:[],validatorUrl:null,persistAuthorization:false,displayOperationId:true,defaultModelsExpandDepth:1});</script></body></html>`);
console.log(`Built ${pages.length} pages and ${operations.length} API operations in internal/docsite/dist`);
