import { defineCollection } from 'astro:content';
import { docsLoader } from '@astrojs/starlight/loaders';
import { docsSchema } from '@astrojs/starlight/schema';

export const collections = {
  docs: defineCollection({
    loader: docsLoader({
      generateId: ({ entry }) => {
        const withoutExt = entry.replace(/\.(mdx?|md|markdown)$/i, '');
        if (withoutExt === 'index') return '';
        return withoutExt.replace(/\/index$/, '');
      },
    }),
    schema: docsSchema(),
  }),
};
