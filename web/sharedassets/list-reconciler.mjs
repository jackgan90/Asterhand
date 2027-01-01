/**
 * Keep one DOM node per stable key. The caller owns the container and updates
 * text and attributes in place, including when switching locale.
 * @template T, K
 * @template {Element} N
 * @param {Element} container
 * @param {{ key: (item:T)=>K, create: (item:T)=>N, update: (node:N,item:T)=>void,
 *           dispose?: (node:N)=>void }} adapter
 */
export function createListReconciler(container, {key, create, update, dispose}) {
  const nodes = new Map();
  /** @param {T[]} items */
  return function reconcile(items) {
    const {scrollTop, scrollLeft} = container;
    const ordered = new Map(items.map(item => [key(item), item]));
    for (const [id, node] of nodes) {
      if (ordered.has(id)) continue;
      dispose?.(node);
      node.remove();
      nodes.delete(id);
    }
    let index = 0;
    for (const [id, item] of ordered) {
      let node = nodes.get(id);
      if (!node) {
        node = create(item);
        nodes.set(id, node);
      }
      update(node, item);
      placeRow(container, node, index++);
    }
    if (container.scrollTop !== scrollTop) container.scrollTop = scrollTop;
    if (container.scrollLeft !== scrollLeft) container.scrollLeft = scrollLeft;
  };
}

// insertBefore detaches a moved row, losing focus, IME composition and the
// caret. Move its preceding siblings instead if the active editor is inside.
/** @param {Element} container @param {Element} node @param {number} index */
function placeRow(container, node, index) {
  const before = container.children[index] ?? null;
  if (node === before) return;
  const active = container.ownerDocument?.activeElement;
  if (node.parentElement === container && active && node.contains(active)) {
    const after = node.nextElementSibling;
    while (container.children[index] !== node) container.insertBefore(container.children[index], after);
  } else {
    container.insertBefore(node, before);
  }
}
