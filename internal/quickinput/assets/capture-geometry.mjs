// All document coordinates are relative to the unrotated source. Only this
// boundary maps them to a rotated crop, then to CSS pixels in the viewport.
export const clamp = (n, min, max) => Math.min(Math.max(n, min), Math.max(min, max));
export const right = r => r.x + r.width;
export const bottom = r => r.y + r.height;
export const contains = (r, p) => p.x >= r.x && p.y >= r.y && p.x < right(r) && p.y < bottom(r);
export const sameRect = (a, b) => a.x === b.x && a.y === b.y && a.width === b.width && a.height === b.height;

// innerWidth and innerHeight round to whole CSS pixels. When the bitmap
// matches the physical surface, recover the actual pixel before mapping
// its center into the displayed image, just like the initial native cursor.
export function desktopPointer(v, p, ratio) {
  const {width, height} = v.bounds;
  if (!ratio || Math.round(width / ratio) !== Math.round(width * v.sx) ||
      Math.round(height / ratio) !== Math.round(height * v.sy)) return p;
  return display(v, {x: Math.round(p.x * ratio) + 0.5, y: Math.round(p.y * ratio) + 0.5});
}

// Resolve Z order before expanding a taskbar hit to the pointer's display.
// A popup in front of the taskbar must remain selectable.
export function windowAt(windows, v, p, screen) {
  if (!p || !contains(v.bounds, {x: (p.x - v.x) / v.sx, y: (p.y - v.y) / v.sy})) return null;
  const point = pixel(v, p);
  const hit = windows.find(rect => contains(rect, point));
  return hit?.taskbar ? screen : hit ?? null;
}

export function exceedsDrag(v, start, point, monitor) {
  return Math.abs(point.x - start.x) > monitor.dragX * v.sx ||
    Math.abs(point.y - start.y) > monitor.dragY * v.sy;
}

export function between(a, b) {
  return {
    x: Math.min(a.x, b.x), y: Math.min(a.y, b.y),
    width: Math.abs(a.x - b.x), height: Math.abs(a.y - b.y),
  };
}

export function move(r, dx, dy, bounds) {
  return {
    ...r,
    x: clamp(r.x + dx, bounds.x, right(bounds) - r.width),
    y: clamp(r.y + dy, bounds.y, bottom(bounds) - r.height),
  };
}

export function resize(r, handle, dx, dy, bounds) {
  const x = handle.includes('w') ? clamp(r.x + dx, bounds.x, right(r) - 1) : r.x;
  const y = handle.includes('n') ? clamp(r.y + dy, bounds.y, bottom(r) - 1) : r.y;
  const x2 = handle.includes('e') ? clamp(right(r) + dx, r.x + 1, right(bounds)) : right(r);
  const y2 = handle.includes('s') ? clamp(bottom(r) + dy, r.y + 1, bottom(bounds)) : bottom(r);
  return {x, y, width: x2 - x, height: y2 - y};
}

// Keep adjacent targets apart even for a one-pixel selection. Center and
// edge midpoints stay distinct, so the selection can still be moved.
export function handles(r) {
  const cx = r.x + r.width / 2;
  const cy = r.y + r.height / 2;
  const dx = Math.max(14, r.width / 2);
  const dy = Math.max(14, r.height / 2);
  return {
    nw: {x: cx - dx, y: cy - dy}, n: {x: cx, y: cy - dy}, ne: {x: cx + dx, y: cy - dy},
    w: {x: cx - dx, y: cy}, e: {x: cx + dx, y: cy},
    sw: {x: cx - dx, y: cy + dy}, s: {x: cx, y: cy + dy}, se: {x: cx + dx, y: cy + dy},
  };
}

export function hitHandle(r, p) {
  return Object.entries(handles(r)).find(([, at]) => Math.abs(p.x - at.x) <= 6 && Math.abs(p.y - at.y) <= 6)?.[0];
}

export function rotated(width, height, turns) {
  return {x: 0, y: 0, width: turns % 2 ? height : width, height: turns % 2 ? width : height};
}

export function turnPoint(p, r, turns) {
  const x = p.x - r.x;
  const y = p.y - r.y;
  switch (turns) {
    case 1: return {x: r.height - y, y: x};
    case 2: return {x: r.width - x, y: r.height - y};
    case 3: return {x: y, y: r.width - x};
    default: return {x, y};
  }
}

export function sourcePoint(p, r, turns) {
  const q = turnPoint(p, rotated(r.width, r.height, turns), (4 - turns) % 4);
  return {x: q.x + r.x, y: q.y + r.y};
}

export function mapRect(r, transform) {
  return between(transform(r), transform({x: right(r), y: bottom(r)}));
}

export function viewport(source, turns, width, height, edit, scale = null) {
  const bounds = rotated(source.width, source.height, turns);
  if (!edit) return {x: 0, y: 0, sx: width / source.width, sy: height / source.height, bounds};
  const sx = scale ?? Math.min(1, Math.max(1, width - 40) / bounds.width,
    Math.max(1, height - 136) / bounds.height);
  return {
    x: (width - sx * bounds.width) / 2,
    y: (height - sx * bounds.height - Math.min(72, height / 4)) / 2,
    sx, sy: sx, bounds,
  };
}

export function pan(v, dx, dy, width, height) {
  const w = v.bounds.width * v.sx;
  const h = v.bounds.height * v.sy;
  const margin = Math.min(36, width / 2, height / 2, w, h);
  return {...v, x: clamp(v.x + dx, margin - w, width - margin), y: clamp(v.y + dy, margin - h, height - margin)};
}

export function zoom(v, focus, scale, width, height) {
  const sx = clamp(scale, Math.min(0.05, v.sx), 16);
  return pan({...v, sx, sy: sx}, (focus.x - v.x) * (1 - sx / v.sx),
    (focus.y - v.y) * (1 - sx / v.sy), width, height);
}

export function display(v, p) {
  return {x: v.x + p.x * v.sx, y: v.y + p.y * v.sy};
}

export function pixel(v, p) {
  return {
    x: clamp(Math.floor((p.x - v.x) / v.sx), 0, v.bounds.width - 1),
    y: clamp(Math.floor((p.y - v.y) / v.sy), 0, v.bounds.height - 1),
  };
}

// A pointer over the last physical pixel can never reach the exclusive
// right/bottom edge of a full-screen window. Snap those two edges explicitly.
export function boundary(v, p) {
  const axis = (a, size) => a > 0 && Math.round(a) >= size - 1 ? size : clamp(Math.round(a), 0, size);
  return {
    x: axis((p.x - v.x) / v.sx, v.bounds.width),
    y: axis((p.y - v.y) / v.sy, v.bounds.height),
  };
}

export function nearest(monitors, p) {
  let best = Infinity;
  let found;
  for (const m of monitors) {
    if (contains(m, p)) return m;
    const distance = Math.hypot(p.x - clamp(p.x, m.x, right(m)), p.y - clamp(p.y, m.y, bottom(m)));
    if (distance < best) {
      best = distance;
      found = m;
    }
  }
  return found;
}

export function floatAt(region, size, monitor, manual) {
  const gap = Math.min(10, Math.max(0, (monitor.width - size.width) / 2));
  let x = right(region) - size.width;
  let y = bottom(region) + 14;
  if (y + size.height + gap > bottom(monitor)) {
    const above = region.y - size.height - 14;
    y = above >= monitor.y + gap ? above : bottom(monitor) - size.height - gap;
  }
  return {
    x: clamp(manual?.x ?? x, monitor.x + gap, right(monitor) - size.width - gap),
    y: clamp(manual?.y ?? y, monitor.y + gap, bottom(monitor) - size.height - gap),
  };
}
