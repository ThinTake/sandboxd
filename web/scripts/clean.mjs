import { rmSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, resolve } from 'node:path';

// The embedded bundle is fully regenerated on every build; stale hashed chunks
// from previous builds must not survive (they would still be embedded by Go).
const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
rmSync(resolve(root, '../internal/webui/dist'), { recursive: true, force: true });
