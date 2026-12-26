// Edges follow the Win32 WMSZ numbering. Keep the grips outside main so
// they never contribute to the compact editor's content measurement.
export function installWindowLayout({query, listen, editor, bridge, viewport, state, scroll}) {
  const divider = query('sidebar-divider');
  if (!divider) return;
  const panel = query('chat-panel');
  const header = document.querySelector('header');
  const grips = query('resize-grips');
  for (const [index, direction] of ['w','e','n','nw','ne','s','sw','se'].entries()) {
    const grip = document.createElement('div');
    grip.className = 'grip-' + direction;
    grip.style.cursor = direction + '-resize';
    listen(grip, 'mousedown', event => {
      if (event.button !== 0) return;
      event.preventDefault();
      editor.post('size_edge', {edge: index + 1});
    });
    grips.append(grip);
  }
  listen(header, 'contextmenu', event => {
    if (event.target.closest('button')) return;
    event.preventDefault();
    editor.post('layout_menu');
  });

  let split = 0, pointer = null, prior = 0;
  function apply(value) {
    split = value;
    if (value) panel.style.setProperty('--sidebar-size', (value / 100) + '%');
    else panel.style.removeProperty('--sidebar-size');
  }
  function update(value) {
    if (split !== value) viewport.preserveReading(() => apply(value));
  }
  function persist() {
    editor.post('sidebar_split', {split});
  }
  function resize(x) {
    const {width, left} = panel.getBoundingClientRect();
    if (width < 618) return;
    const size = Math.max(204, Math.min(width - 360, x - left));
    update(Math.round(size * 10000 / width));
  }
  listen(divider, 'pointerdown', event => {
    if (event.button !== 0 || pointer !== null) return;
    pointer = event.pointerId;
    prior = split;
    divider.setPointerCapture(pointer);
    divider.classList.add('dragging');
    event.preventDefault();
  });
  listen(divider, 'pointermove', event => {
    if (pointer === event.pointerId) resize(event.clientX);
  });
  listen(divider, 'lostpointercapture', event => {
    if (pointer !== event.pointerId) return;
    divider.classList.remove('dragging');
    pointer = null;
    if (split !== prior) persist();
  });
  listen(divider, 'dblclick', () => {update(0); persist();});
  listen(divider, 'keydown', event => {
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
    event.preventDefault();
    resize(query('chat-sidebar').getBoundingClientRect().right + (event.key === 'ArrowLeft' ? -12 : 12));
    persist();
  });

  // Capture before USER32 starts changing the viewport, while the old
  // wrapping is still available. Keep the same message under the reader.
  let reading;
  function capture() {
    if (!state.draft.expanded || !scroll.clientHeight) return;
    const edge = scroll.getBoundingClientRect().top;
    const node = [...query('chat-messages').children].find(el => el.getBoundingClientRect().bottom > edge);
    reading = {selection:state.selection.epoch, latest:viewport.followsLatest(), node, offset:node?.getBoundingClientRect().top - edge};
  }
  function restore() {
    if (!reading || reading.selection !== state.selection.epoch || !scroll.clientHeight) return;
    if (reading.latest) scroll.scrollTop = scroll.scrollHeight;
    else if (reading.node?.isConnected) {
      scroll.scrollTop += reading.node.getBoundingClientRect().top - scroll.getBoundingClientRect().top - reading.offset;
    }
  }
  listen(window, 'resize', restore);
  return bridge.subscribe(message => {
    if (message.kind === 'init' && message.split) apply(message.split);
    if (message.kind === 'layout_reset') update(0);
    if (message.kind === 'size_start') capture();
    if (message.kind === 'size_end') {restore(); reading = null;}
  });
}
