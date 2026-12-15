// Inactive text stays in this window. The file service holds the originals;
// a slot name alone never authorizes reading or sending an attachment.
const slot = view => view.id || (view.quick ? '' : 'new');
const key = view => JSON.stringify([view.address.node_id,view.address.role_id || 'default',slot(view)]);

export function conversationDrafts({editor, images}) {
  const saved = new Map();
  let active;
  function start(view) {
    if (active || !view?.address?.node_id) return;
    active = view;
    images?.bindDraft(slot(view));
  }
  function switchTo(from, to, snapshot, text = snapshot.text) {
    const previous = active ?? from;
    // An inline assistant query temporarily occupies the draft. Only restore
    // it here if we stay in this slot, otherwise restore the destination once.
    if (previous && key(previous) === key(to)) {
      if (text !== snapshot.text) editor.restoreDraft(text);
      return;
    }
    if (previous?.address?.node_id) {
      const files = images?.items ?? [];
      if (text || files.length) {
        saved.set(key(previous), {...previous, text, images:files, quality:images?.quality});
      } else saved.delete(key(previous));
    }
    const next = saved.get(key(to));
    active = to;
    saved.delete(key(to));
    editor.restoreDraft(next?.text ?? '');
    images?.activate(slot(to), next?.images ?? [], next?.quality);
  }
  function receipt(ids) {
    if (!ids?.length) return;
    for (const [name,item] of saved) {
      item.images = item.images.filter(file => !ids.includes(file.id));
      if (!item.images.length && !item.text) saved.delete(name);
    }
  }
  return {
    start, switchTo, receipt,
    items:() => Array.from(saved.values()),
    has:(address,id,quick=false) => saved.has(key({address,id,quick})),
    claim(address,id) {
      // Preparation binds the current composition. Do not touch its revision
      // or the editor's compare-and-clear against the original send.
      active = {address,id,quick:false};
      return images?.claimDraft(slot(active));
    },
  };
}
