const fs = require('node:fs');
const path = require('node:path');
function visit(dir) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const file = path.join(dir, entry.name);
    if (entry.isDirectory()) visit(file);
    else if (file.endsWith('.ts')) {
      const source = fs.readFileSync(file, 'utf8');
      fs.writeFileSync(file, source.replace(/(from\s+['"])(\.{1,2}\/[^'"]+)(['"])/g, '$1$2.ts$3'));
    }
  }
}
visit('server/generated/api');
