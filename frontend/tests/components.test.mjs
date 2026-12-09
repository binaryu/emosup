import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { join } from 'node:path'

// A missing global registration silently renders an inert <el-*> shell.
// Keep the existing manual registry, but verify it covers every used tag.
test('all Element Plus tags used by views have a registered component', () => {
  const root = fileURLToPath(new URL('../src', import.meta.url))
  const registry = readFileSync(join(root, 'plugins/element-plus.ts'), 'utf8')
  const names = registry.match(/const components: Component\[\] = \[([\s\S]*?)\]/)[1].match(/El\w+/g)
  const registered = new Set(names.map(name => name.replace(/[A-Z]/g, letter => `-${letter.toLowerCase()}`).slice(1)))
  function check(dir) {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const path = join(dir, entry.name)
      if (entry.isDirectory()) check(path)
      else if (entry.name.endsWith('.vue')) {
        for (const [, tag] of readFileSync(path, 'utf8').matchAll(/<(el-[a-z-]+)/g)) {
          assert.ok(registered.has(tag), `${tag} in ${path} is not registered`)
        }
      }
    }
  }
  check(root)
})
