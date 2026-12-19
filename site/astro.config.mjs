import { defineConfig } from 'astro/config'
import starlight from '@astrojs/starlight'
import starlightImageZoom from 'starlight-image-zoom'

export default defineConfig({
  site: 'https://lukaskoebe.github.io',
  base: '/sandbox-studio',
  trailingSlash: 'always',
  // Screenshots are already compressed JPEGs; keep builds free of native image tools.
  image: { service: { entrypoint: 'astro/assets/services/noop' } },
  integrations: [
    starlight({
      title: 'Sandbox Studio',
      // Screenshots open full size on click.
      plugins: [starlightImageZoom()],
      description:
        'AI teammates that work safely on your computer: Claude Code, Codex and OpenCode in their own microVM sandboxes.',
      logo: { light: './src/assets/logo-light.svg', dark: './src/assets/logo-dark.svg' },
      head: [
        {
          tag: 'meta',
          attrs: {
            property: 'og:image',
            content: 'https://lukaskoebe.github.io/sandbox-studio/video/overview.jpg',
          },
        },
        { tag: 'meta', attrs: { name: 'twitter:card', content: 'summary_large_image' } },
        { tag: 'meta', attrs: { name: 'theme-color', content: '#0e1214' } },
      ],
      components: {
        // The landing page's hero, with the install command and the overview video.
        Hero: './src/components/Hero.astro',
        // A Docs link on the landing page, on phones too.
        Header: './src/components/Header.astro',
        // The alpha note above every docs page.
        Banner: './src/components/Banner.astro',
      },
      expressiveCode: {
        styleOverrides: {
          borderRadius: '8px',
          borderColor: 'var(--sl-color-hairline-light)',
          codeFontFamily: 'var(--__sl-font-mono)',
          uiFontFamily: 'var(--__sl-font)',
          codeFontSize: '0.875rem',
          frames: {
            shadowColor: 'transparent',
            editorTabBarBackground: 'var(--ss-surface)',
            terminalTitlebarBackground: 'var(--ss-surface)',
            terminalBackground: 'var(--ss-code-bg)',
            editorBackground: 'var(--ss-code-bg)',
          },
        },
      },
      social: [
        {
          icon: 'github',
          label: 'GitHub',
          href: 'https://github.com/lukaskoebe/sandbox-studio',
        },
      ],
      editLink: {
        baseUrl:
          'https://github.com/lukaskoebe/sandbox-studio/edit/main/site/src/content/docs/',
      },
      customCss: ['./src/styles/custom.css'],
      sidebar: [
        {
          label: 'Start here',
          items: ['getting-started', 'environments'],
        },
        {
          label: 'Use Studio',
          items: [
            'chat',
            'sandboxes',
            'network',
            'secrets',
            'mcp-servers',
            'teammates-providers',
            'apps',
            'lead',
            'templates',
            'checkpoints',
            'memory',
            'browser',
            'git-review',
            'tui',
            'cli',
            'remote-access',
          ],
        },
        {
          label: 'Reference',
          items: ['comparison', 'network-and-privacy', 'threat-model', 'troubleshooting', 'developers'],
        },
      ],
    }),
  ],
})
