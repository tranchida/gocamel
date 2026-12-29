import { visit } from 'unist-util-visit';

function escapeAttr(str) {
  return str
    .replace(/&/g, '&amp;')
    .replace(/"/g, '&quot;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;');
}

export function remarkMermaid() {
  return (tree) => {
    visit(tree, 'code', (node, index, parent) => {
      if (node.lang !== 'mermaid' || !parent || typeof index !== 'number') return;
      const encoded = escapeAttr(node.value);
      parent.children[index] = {
        type: 'html',
        value: `<div class="gc-mermaid not-content" data-mermaid="${encoded}"><pre class="gc-mermaid-fallback">${escapeAttr(node.value)}</pre></div>`,
      };
    });
  };
}
