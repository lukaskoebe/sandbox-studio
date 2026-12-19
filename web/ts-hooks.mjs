// Lets `node --test --import ./ts-hooks.mjs` run the unit tests in src. Node strips the types of
// TypeScript files itself, but some distributions' builds leave that out, Debian's among them.
import { readFileSync } from "node:fs"
import { registerHooks } from "node:module"
import { fileURLToPath } from "node:url"
import ts from "typescript"

if (!process.features.typescript)
  registerHooks({
    load(url, context, next) {
      if (!url.startsWith("file:") || !url.endsWith(".ts"))
        return next(url, context)
      const { outputText } = ts.transpileModule(
        readFileSync(fileURLToPath(url), "utf8"),
        {
          compilerOptions: {
            module: ts.ModuleKind.ESNext,
            target: ts.ScriptTarget.ES2023,
            verbatimModuleSyntax: true,
          },
        }
      )
      return { format: "module", source: outputText, shortCircuit: true }
    },
  })
