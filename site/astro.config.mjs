import { defineConfig, passthroughImageService } from 'astro/config';
import starlight from '@astrojs/starlight';
import { remarkMermaid } from './src/plugins/remark-mermaid.mjs';

export default defineConfig({
  site: 'https://gocamel.tranchida.cloud',
  image: {
    service: passthroughImageService(),
  },
  markdown: {
    remarkPlugins: [remarkMermaid],
  },
  integrations: [
    starlight({
      title: 'GoCamel',
      description: 'Enterprise Integration Framework for Go — Fluent DSL, EIPs, YAML routes, and 20+ modular components.',
      favicon: '/favicon.svg',
      head: [
        {
          tag: 'meta',
          attrs: {
            property: 'og:image',
            content: 'https://gocamel.tranchida.cloud/og-image.png',
          },
        },
        {
          tag: 'meta',
          attrs: {
            property: 'og:image:type',
            content: 'image/png',
          },
        },
        {
          tag: 'meta',
          attrs: {
            property: 'og:image:width',
            content: '1200',
          },
        },
        {
          tag: 'meta',
          attrs: {
            property: 'og:image:height',
            content: '627',
          },
        },
        {
          tag: 'meta',
          attrs: {
            property: 'og:image:alt',
            content: 'GoCamel — Enterprise Integration Patterns in Go',
          },
        },
        {
          tag: 'meta',
          attrs: {
            name: 'twitter:image',
            content: 'https://gocamel.tranchida.cloud/og-image.png',
          },
        },
      ],
      defaultLocale: 'en',
      locales: {
        en: {
          label: 'English',
          lang: 'en',
        },
        fr: {
          label: 'Français',
          lang: 'fr',
        },
      },
      social: [
        {
          icon: 'github',
          label: 'GitHub',
          href: 'https://github.com/tranchida/gocamel',
        },
      ],
      editLink: {
        baseUrl: 'https://github.com/tranchida/gocamel/edit/main/site/',
      },
      components: {
        Head: './src/components/Head.astro',
        SiteTitle: './src/components/SiteTitle.astro',
      },
      customCss: [
        '@fontsource/plus-jakarta-sans/500.css',
        '@fontsource/plus-jakarta-sans/600.css',
        '@fontsource/plus-jakarta-sans/700.css',
        '@fontsource/plus-jakarta-sans/800.css',
        '@fontsource/ibm-plex-sans/400.css',
        '@fontsource/ibm-plex-sans/500.css',
        '@fontsource/ibm-plex-sans/600.css',
        '@fontsource/jetbrains-mono/400.css',
        '@fontsource/jetbrains-mono/500.css',
        './src/styles/custom.css',
      ],
      expressiveCode: {
        themes: ['github-dark-default', 'github-light-default'],
        styleOverrides: {
          borderRadius: '0.5rem',
          codeFontFamily: '"JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, monospace',
          codeFontSize: '0.86rem',
          codeLineHeight: '1.6',
        },
      },
      sidebar: [
        {
          label: 'Getting Started',
          translations: { fr: 'Démarrage' },
          items: [
            {
              label: 'Installation',
              translations: { fr: 'Installation' },
              slug: 'installation',
            },
            {
              label: 'Quick Start',
              translations: { fr: 'Démarrage rapide' },
              slug: 'quickstart',
            },
            {
              label: 'Features & Security',
              translations: { fr: 'Fonctionnalités & Sécurité' },
              slug: 'features',
            },
          ],
        },
        {
          label: 'Core Guide',
          translations: { fr: 'Guide principal' },
          items: [
            {
              label: 'Core Concepts',
              translations: { fr: 'Concepts fondamentaux' },
              slug: 'concepts',
            },
            {
              label: 'Architecture',
              translations: { fr: 'Architecture' },
              slug: 'architecture',
            },
            {
              label: 'Enterprise Integration Patterns',
              translations: { fr: 'Patterns EIP' },
              slug: 'eip',
            },
            {
              label: 'Simple Language',
              translations: { fr: 'Langage Simple' },
              slug: 'simple-language',
            },
            {
              label: 'YAML DSL',
              translations: { fr: 'DSL YAML' },
              slug: 'yaml-dsl',
            },
          ],
        },
        {
          label: 'Ecosystem & Operations',
          translations: { fr: 'Écosystème & Exploitation' },
          items: [
            {
              label: 'Components Reference',
              translations: { fr: 'Référence des composants' },
              slug: 'components',
            },
            {
              label: 'Configuration',
              translations: { fr: 'Configuration' },
              slug: 'configuration',
            },
            {
              label: 'Examples',
              translations: { fr: 'Exemples' },
              slug: 'examples',
            },
            {
              label: 'API Reference',
              translations: { fr: 'Référence API' },
              slug: 'reference',
            },
          ],
        },
        {
          label: 'Releases',
          translations: { fr: 'Versions' },
          collapsed: true,
          items: [{ autogenerate: { directory: 'releases' } }],
        },
      ],
    }),
  ],
});
