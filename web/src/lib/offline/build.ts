let build: string | undefined

/**
 * The build this page runs, by its entry script: the name changes with anything the page is made
 * of. "/" in the dev server, which has no such script.
 */
export function pageBuild(): string {
  build ??= new URL(
    document.querySelector<HTMLScriptElement>(
      'script[type="module"][src^="/assets/"]'
    )?.src ?? "/",
    window.location.origin
  ).pathname
  return build
}
