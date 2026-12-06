import react from '@vitejs/plugin-react'
import { defineConfig, type Plugin } from 'vite'
import tailwindcss from '@tailwindcss/vite'
import { existsSync, rmSync } from 'node:fs'
import { fileURLToPath, URL } from 'node:url'
import { join } from 'node:path'

// https://vite.dev/config/
function excludeDevelopmentAssets(): Plugin {
  const developmentOnly = ['scene-morph-mask-v7.png']
  return {
    name: 'exclude-development-assets',
    apply: 'build',
    closeBundle() {
      const output = fileURLToPath(new URL('./dist', import.meta.url))
      for (const name of developmentOnly) {
        const path = join(output, name)
        if (existsSync(path)) rmSync(path, { force: true })
      }
    },
  }
}

function guardPanelEntry(): Plugin {
  const deferred = /\/src\/(?:components\/(?:settings-editor|schedule-chart|live-scene-stage|sky-canvas)|lib\/(?:weather-city-search|wind-rain-runtime))\.[jt]sx?$|\/node_modules\/(?:three|three\.quarks|@pmndrs\/vanilla)\//
  return {
    name: 'guard-panel-entry',
    apply: 'build',
    generateBundle(_options, bundle) {
      const checked = new Set<string>()
      const visit = (name: string) => {
        if (checked.has(name)) return
        checked.add(name)
        const chunk = bundle[name]
        if (chunk?.type !== 'chunk') return
        for (const id of chunk.moduleIds) if (deferred.test(id.replaceAll('\\', '/'))) {
          this.error(`Deferred panel module in the eager entry graph: ${id}`)
        }
        chunk.imports.forEach(visit)
      }
      for (const chunk of Object.values(bundle)) if (chunk.type === 'chunk' && chunk.isEntry) visit(chunk.fileName)
    },
  }
}

export default defineConfig({
  plugins: [react(), tailwindcss(), excludeDevelopmentAssets(), guardPanelEntry(), { name: 'dev-policy', transformIndexHtml(html, context) { return context.server ? html.replace(/<meta http-equiv="Content-Security-Policy"[^>]*\/>/, '') : html } }],
  resolve: { dedupe: ['three'], alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: { host: '127.0.0.1', port: 5183, strictPort: true, hmr: { host: '127.0.0.1', port: 5183, protocol: 'ws' } },
})
