import { createHash } from "node:crypto"
import { readdir, readFile, writeFile } from "node:fs/promises"
import { join } from "node:path"
import type { Plugin } from "vite"

/** The line of public/sw.js that the build fills in. */
const line = 'const SHELL = { version: "", index: "", files: [] }'

/**
 * Tells the service worker which files make up the app, so that it can open without Studio
 * (public/sw.js): the index, the scripts and styles of this build, and the public files.
 *
 * Left out is what highlights a language, about two thirds of the build: each grammar, and the
 * workers' own files, which only diffs use. Without Studio there are no diffs, and the code in a
 * thread shows plain if its grammar isn't there.
 */
export function shellFiles(): Plugin {
  let publicDir = ""
  return {
    name: "studio-shell-files",
    apply: "build",
    configResolved(config) {
      publicDir = config.publicDir
    },
    async writeBundle({ dir }, bundle) {
      if (!dir) throw new Error("shell-files: the build has no directory")
      const files = Object.values(bundle)
        .filter((f) =>
          f.type === "chunk"
            ? f.moduleIds.length === 0 || !f.moduleIds.every(isGrammar)
            : f.fileName.startsWith("assets/") && !f.fileName.endsWith(".js")
        )
        .map((f) => `/${f.fileName}`)
      for (const name of await readdir(publicDir))
        if (name !== "sw.js" && name !== "robots.txt") files.push(`/${name}`)
      files.sort()

      const index = sha256(await readFile(join(dir, "index.html")))
      const path = join(dir, "sw.js")
      const worker = await readFile(path, "utf8")
      if (!worker.includes(line))
        throw new Error("shell-files: public/sw.js lost the line to fill in")
      // The public files keep their names, so what is in them counts too.
      const version = createHash("sha256").update(index).update(worker)
      for (const f of files) {
        version.update(f)
        if (!f.startsWith("/assets/"))
          version.update(await readFile(join(dir, f.slice(1))))
      }
      const shell = {
        version: version.digest("hex").slice(0, 16),
        index,
        files,
      }
      await writeFile(
        path,
        worker.replace(line, () => `const SHELL = ${JSON.stringify(shell)}`)
      )
    },
  }
}

const isGrammar = (id: string) => /\/@shikijs\/(langs|themes)\//.test(id)

const sha256 = (data: Buffer) => createHash("sha256").update(data).digest("hex")
