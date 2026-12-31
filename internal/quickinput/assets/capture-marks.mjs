// Pure geometry, hit-testing, handle projection and infinite-plane transforms
// for editable annotation marks (rectangle, ellipse, arrow, text).
//
// All marks live on an unbounded unrotated source coordinate plane; the crop
// selection or image canvas acts purely as a clipping viewport.
import {between, bottom, clamp, display, mapRect, right, sourcePoint, turnPoint} from './capture-geometry.mjs';
import {isEditableMark, MIN_ARROW_LENGTH, MIN_SHAPE_SIZE, ranges} from './capture-document.mjs';
import {arrowGeometry, textBounds, textSize} from './capture-render.mjs';

export const HANDLE_HIT_RADIUS_PX = 6;
export const MIN_STROKE_HIT_PX = 6;
export const STROKE_HIT_PAD_PX = 3;
export const TEXT_HIT_PAD_PX = 4;
export const MARK_DRAG_DEADZONE_PX = 3;
export const MAX_PLANE_COORD = 1_000_000;
const MIN_MIDPOINT_SPAN_PX = 18;

/**
 * @typedef {{x: number, y: number}} Point
 * @typedef {{x: number, y: number, width: number, height: number}} Rect
 * @typedef {{x: number, y: number, sx: number, sy: number, bounds: Rect}} Viewport
 * @typedef {{v: Viewport, source: Rect, turns: number, ctx: any}} MarkSpace
 * @typedef {'nw' | 'n' | 'ne' | 'e' | 'se' | 's' | 'sw' | 'w'} BoxHandle
 * @typedef {'nw' | 'ne' | 'se' | 'sw'} CornerHandle
 * @typedef {'start' | 'end'} ArrowHandle
 * @typedef {BoxHandle | ArrowHandle} MarkHandle
 * @typedef {{id: MarkHandle, x: number, y: number}} PlacedHandle
 * @typedef {{box: Rect | null, handles: PlacedHandle[]}} MarkOverlay
 */

const ZERO_RECT = {x: 0, y: 0, width: 0, height: 0};

const clampPlane = n => clamp(Number.isFinite(n) ? n : 0, -MAX_PLANE_COORD, MAX_PLANE_COORD);

/**
 * @param {Point} srcPt
 * @param {MarkSpace} space
 * @returns {Point}
 */
function toDisplay(srcPt, space) {
  return display(space.v, turnPoint(srcPt, space.source, space.turns));
}

/**
 * @param {Point} deltaDisplay
 * @param {MarkSpace} space
 * @returns {Point}
 */
function displayDeltaToView(deltaDisplay, space) {
  return {
    x: Math.round(deltaDisplay.x / space.v.sx),
    y: Math.round(deltaDisplay.y / space.v.sy),
  };
}

/**
 * @param {number} dxView
 * @param {number} dyView
 * @param {number} turns
 * @returns {Point}
 */
function viewDeltaToSource(dxView, dyView, turns) {
  return sourcePoint({x: dxView, y: dyView}, ZERO_RECT, turns);
}

/**
 * @param {number} strokeSourcePx
 * @param {MarkSpace} space
 */
function strokeTolerance(strokeSourcePx, space) {
  const scale = Math.max(space.v.sx, space.v.sy);
  return Math.max(MIN_STROKE_HIT_PX, (strokeSourcePx * scale) / 2 + STROKE_HIT_PAD_PX);
}

/**
 * @param {Point} p
 * @param {Point} a
 * @param {Point} b
 */
function pointToSegmentDistance(p, a, b) {
  const dx = b.x - a.x;
  const dy = b.y - a.y;
  const len2 = dx * dx + dy * dy;
  const t = len2 > 0 ? clamp(((p.x - a.x) * dx + (p.y - a.y) * dy) / len2, 0, 1) : 0;
  return Math.hypot(p.x - (a.x + t * dx), p.y - (a.y + t * dy));
}

/**
 * @param {Point} p
 * @param {Point} a
 * @param {Point} b
 * @param {Point} c
 */
function pointInTriangle(p, a, b, c) {
  const cross = (u, v, w) => (v.x - u.x) * (w.y - u.y) - (v.y - u.y) * (w.x - u.x);
  const d1 = cross(p, a, b);
  const d2 = cross(p, b, c);
  const d3 = cross(p, c, a);
  return !((d1 < 0 || d2 < 0 || d3 < 0) && (d1 > 0 || d2 > 0 || d3 > 0));
}

/**
 * @param {Rect} r
 * @param {boolean} withMidpoints
 * @returns {PlacedHandle[]}
 */
function rectHandles(r, withMidpoints) {
  const x2 = right(r);
  const y2 = bottom(r);
  const cx = r.x + r.width / 2;
  const cy = r.y + r.height / 2;
  /** @type {PlacedHandle[]} */
  const list = [
    {id: 'nw', x: r.x, y: r.y},
    {id: 'ne', x: x2, y: r.y},
    {id: 'se', x: x2, y: y2},
    {id: 'sw', x: r.x, y: y2},
  ];
  if (withMidpoints) {
    if (r.width >= MIN_MIDPOINT_SPAN_PX) {
      list.push({id: 'n', x: cx, y: r.y}, {id: 's', x: cx, y: y2});
    }
    if (r.height >= MIN_MIDPOINT_SPAN_PX) {
      list.push({id: 'w', x: r.x, y: cy}, {id: 'e', x: x2, y: cy});
    }
  }
  return list;
}

/**
 * @param {any} mark
 * @param {MarkSpace} space
 * @returns {Rect}
 */
function shapeDisplayBox(mark, space) {
  return mapRect(between(mark, mark.end), p => toDisplay(p, space));
}

/**
 * @param {any} base
 * @param {Point} deltaDisplay
 * @param {MarkSpace} space
 */
function moveTwoPointMark(base, deltaDisplay, space) {
  const dv = displayDeltaToView(deltaDisplay, space);
  const dp = viewDeltaToSource(dv.x, dv.y, space.turns);
  return {
    ...base,
    x: clampPlane(base.x + dp.x),
    y: clampPlane(base.y + dp.y),
    end: {x: clampPlane(base.end.x + dp.x), y: clampPlane(base.end.y + dp.y)},
  };
}

/**
 * @param {any} base
 * @param {BoxHandle} handle
 * @param {Point} deltaDisplay
 * @param {MarkSpace} space
 */
function resizeBoxMark(base, handle, deltaDisplay, space) {
  const dv = displayDeltaToView(deltaDisplay, space);
  const viewRect = mapRect(between(base, base.end), p => turnPoint(p, space.source, space.turns));
  const r2 = right(viewRect);
  const b2 = bottom(viewRect);
  // Never cross the opposite edge; clamp against opposite edge at MIN_SHAPE_SIZE.
  const x1 = handle.includes('w') ? clampPlane(Math.min(viewRect.x + dv.x, r2 - MIN_SHAPE_SIZE)) : viewRect.x;
  const y1 = handle.includes('n') ? clampPlane(Math.min(viewRect.y + dv.y, b2 - MIN_SHAPE_SIZE)) : viewRect.y;
  const x2 = handle.includes('e') ? clampPlane(Math.max(r2 + dv.x, viewRect.x + MIN_SHAPE_SIZE)) : r2;
  const y2 = handle.includes('s') ? clampPlane(Math.max(b2 + dv.y, viewRect.y + MIN_SHAPE_SIZE)) : b2;
  const src = mapRect({x: x1, y: y1, width: x2 - x1, height: y2 - y1},
    p => sourcePoint(p, space.source, space.turns));
  return {
    ...base,
    x: clampPlane(src.x),
    y: clampPlane(src.y),
    end: {x: clampPlane(right(src)), y: clampPlane(bottom(src))},
  };
}

/**
 * @param {any} mark
 * @param {Point} p
 * @param {MarkSpace} space
 */
function hitRectangle(mark, p, space) {
  const dr = shapeDisplayBox(mark, space);
  const tol = strokeTolerance(mark.size, space);
  if (p.x < dr.x - tol || p.x > right(dr) + tol || p.y < dr.y - tol || p.y > bottom(dr) + tol) return false;
  if (dr.width <= tol * 2 || dr.height <= tol * 2) return true;
  return p.x <= dr.x + tol || p.x >= right(dr) - tol || p.y <= dr.y + tol || p.y >= bottom(dr) - tol;
}

/**
 * @param {any} mark
 * @param {Point} p
 * @param {MarkSpace} space
 */
function hitEllipse(mark, p, space) {
  const dr = shapeDisplayBox(mark, space);
  const tol = strokeTolerance(mark.size, space);
  const rx = dr.width / 2;
  const ry = dr.height / 2;
  const dx = p.x - (dr.x + rx);
  const dy = p.y - (dr.y + ry);
  const ox = rx + tol;
  const oy = ry + tol;
  if ((dx * dx) / (ox * ox) + (dy * dy) / (oy * oy) > 1) return false;
  if (rx <= tol || ry <= tol) return true;
  const ix = rx - tol;
  const iy = ry - tol;
  return (dx * dx) / (ix * ix) + (dy * dy) / (iy * iy) >= 1;
}

/**
 * @param {any} mark
 * @param {Point} p
 * @param {MarkSpace} space
 */
function hitArrow(mark, p, space) {
  const tol = strokeTolerance(mark.size, space);
  const a = toDisplay(mark, space);
  const b = toDisplay(mark.end, space);
  if (pointToSegmentDistance(p, a, b) <= tol) return true;
  const {dx, dy, length, tip} = arrowGeometry(mark);
  if (length <= 0) return false;
  const ux = dx / length;
  const uy = dy / length;
  const baseX = mark.x + ux * (length - tip);
  const baseY = mark.y + uy * (length - tip);
  const wing = tip * 0.48;
  const leftWing = toDisplay({x: baseX + uy * wing, y: baseY - ux * wing}, space);
  const rightWing = toDisplay({x: baseX - uy * wing, y: baseY + ux * wing}, space);
  if (pointToSegmentDistance(p, leftWing, b) <= tol || pointToSegmentDistance(p, rightWing, b) <= tol) return true;
  return Boolean(mark.solid && pointInTriangle(p, b, leftWing, rightWing));
}

/**
 * @param {any} base
 * @param {ArrowHandle} handle
 * @param {Point} deltaDisplay
 * @param {MarkSpace} space
 */
function resizeArrow(base, handle, deltaDisplay, space) {
  const dv = displayDeltaToView(deltaDisplay, space);
  const dp = viewDeltaToSource(dv.x, dv.y, space.turns);
  const anchor = handle === 'start' ? {x: base.end.x, y: base.end.y} : {x: base.x, y: base.y};
  const orig = handle === 'start' ? {x: base.x, y: base.y} : {x: base.end.x, y: base.end.y};
  let next = {x: clampPlane(orig.x + dp.x), y: clampPlane(orig.y + dp.y)};
  const dx = next.x - anchor.x;
  const dy = next.y - anchor.y;
  const dist = Math.hypot(dx, dy);
  if (dist < MIN_ARROW_LENGTH) {
    const fallbackX = orig.x - anchor.x;
    const fallbackY = orig.y - anchor.y;
    const fallbackDist = Math.hypot(fallbackX, fallbackY);
    const ux = dist > 1e-6 ? dx / dist : (fallbackDist > 1e-6 ? fallbackX / fallbackDist : 1);
    const uy = dist > 1e-6 ? dy / dist : (fallbackDist > 1e-6 ? fallbackY / fallbackDist : 0);
    // Keep strictly >= MIN_ARROW_LENGTH against IEEE 754 rounding.
    const radius = MIN_ARROW_LENGTH + 1e-4;
    next = {x: clampPlane(anchor.x + ux * radius), y: clampPlane(anchor.y + uy * radius)};
  }
  return handle === 'start'
    ? {...base, x: next.x, y: next.y, end: anchor}
    : {...base, x: anchor.x, y: anchor.y, end: next};
}

/**
 * @param {any} mark
 * @param {MarkSpace} space
 * @returns {Rect}
 */
function textViewBox(mark, space) {
  return mapRect(textBounds(space.ctx, mark), p => turnPoint(p, space.source, space.turns));
}

/**
 * @param {any} mark
 * @param {MarkSpace} space
 * @returns {Rect}
 */
function textDisplayBox(mark, space) {
  return mapRect(textViewBox(mark, space), p => display(space.v, p));
}

/**
 * @param {any} mark
 * @param {Point} p
 * @param {MarkSpace} space
 */
function hitText(mark, p, space) {
  const dr = textDisplayBox(mark, space);
  return p.x >= dr.x - TEXT_HIT_PAD_PX && p.x <= right(dr) + TEXT_HIT_PAD_PX &&
    p.y >= dr.y - TEXT_HIT_PAD_PX && p.y <= bottom(dr) + TEXT_HIT_PAD_PX;
}

/**
 * @param {any} base
 * @param {Point} deltaDisplay
 * @param {MarkSpace} space
 */
function moveText(base, deltaDisplay, space) {
  const dv = displayDeltaToView(deltaDisplay, space);
  const dp = viewDeltaToSource(dv.x, dv.y, space.turns);
  return {...base, x: clampPlane(base.x + dp.x), y: clampPlane(base.y + dp.y)};
}

/**
 * Map the local (0, 0) origin corner of a text mark from its rotated view box.
 * @param {Rect} viewRect
 * @param {number} netTurns
 * @returns {Point}
 */
function textOriginFromViewRect(viewRect, netTurns) {
  switch (netTurns) {
    case 1: return {x: right(viewRect), y: viewRect.y};
    case 2: return {x: right(viewRect), y: bottom(viewRect)};
    case 3: return {x: viewRect.x, y: bottom(viewRect)};
    default: return {x: viewRect.x, y: viewRect.y};
  }
}

/**
 * @param {any} base
 * @param {CornerHandle} handle
 * @param {Point} deltaDisplay
 * @param {MarkSpace} space
 */
function resizeText(base, handle, deltaDisplay, space) {
  const dv = displayDeltaToView(deltaDisplay, space);
  const baseView = textViewBox(base, space);
  const baseW = Math.max(1, baseView.width);
  const baseH = Math.max(1, baseView.height);
  const sx = handle.includes('w') ? -1 : 1;
  const sy = handle.includes('n') ? -1 : 1;
  const anchorX = sx < 0 ? right(baseView) : baseView.x;
  const anchorY = sy < 0 ? bottom(baseView) : baseView.y;
  const draggedX = (sx < 0 ? baseView.x : right(baseView)) + dv.x;
  const draggedY = (sy < 0 ? baseView.y : bottom(baseView)) + dv.y;
  // Never cross the opposite anchor corner; shrink smoothly to min font size.
  const targetW = Math.max(1, (draggedX - anchorX) * sx);
  const targetH = Math.max(1, (draggedY - anchorY) * sy);
  const scale = Math.sqrt((targetW / baseW) * (targetH / baseH));
  const [minSize, maxSize] = ranges.text;
  const nextSize = clamp(Math.round(base.size * scale), minSize, maxSize);
  const measured = textSize(space.ctx, {...base, size: nextSize});
  const netTurns = (space.turns - (base.turns || 0) + 4) % 4;
  const nextW = netTurns % 2 ? measured.height : measured.width;
  const nextH = netTurns % 2 ? measured.width : measured.height;
  const nextView = {
    x: sx < 0 ? anchorX - nextW : anchorX,
    y: sy < 0 ? anchorY - nextH : anchorY,
    width: nextW,
    height: nextH,
  };
  const origin = sourcePoint(textOriginFromViewRect(nextView, netTurns), space.source, space.turns);
  return {...base, x: clampPlane(origin.x), y: clampPlane(origin.y), size: nextSize};
}

/** @type {Record<string, {hit: Function, overlay: Function, move: Function, resize: Function}>} */
const markHandlers = {
  rectangle: {
    hit: hitRectangle,
    overlay: (mark, space) => {
      const box = shapeDisplayBox(mark, space);
      return {box, handles: rectHandles(box, true)};
    },
    move: moveTwoPointMark,
    resize: resizeBoxMark,
  },
  ellipse: {
    hit: hitEllipse,
    overlay: (mark, space) => {
      const box = shapeDisplayBox(mark, space);
      return {box, handles: rectHandles(box, true)};
    },
    move: moveTwoPointMark,
    resize: resizeBoxMark,
  },
  arrow: {
    hit: hitArrow,
    overlay: (mark, space) => {
      const start = toDisplay(mark, space);
      const end = toDisplay(mark.end, space);
      return {box: null, handles: [{id: 'start', ...start}, {id: 'end', ...end}]};
    },
    move: moveTwoPointMark,
    resize: resizeArrow,
  },
  text: {
    hit: hitText,
    overlay: (mark, space) => {
      const box = textDisplayBox(mark, space);
      return {box, handles: rectHandles(box, false)};
    },
    move: moveText,
    resize: resizeText,
  },
};

/**
 * @param {any} mark
 * @param {MarkSpace} space
 * @returns {MarkOverlay | null}
 */
export function markOverlay(mark, space) {
  if (!isEditableMark(mark)) return null;
  return markHandlers[mark.tool].overlay(mark, space);
}

/**
 * @param {any} mark
 * @param {Point} displayPt
 * @param {MarkSpace} space
 * @returns {MarkHandle | null}
 */
export function hitMarkHandle(mark, displayPt, space) {
  const view = markOverlay(mark, space);
  if (!view) return null;
  /** @type {MarkHandle | null} */
  let best = null;
  let bestDist = Infinity;
  for (const h of view.handles) {
    if (Math.abs(displayPt.x - h.x) <= HANDLE_HIT_RADIUS_PX &&
        Math.abs(displayPt.y - h.y) <= HANDLE_HIT_RADIUS_PX) {
      const d = Math.hypot(displayPt.x - h.x, displayPt.y - h.y);
      if (d < bestDist) {
        bestDist = d;
        best = h.id;
      }
    }
  }
  return best;
}

/**
 * Hit-test editable marks from topmost to bottommost in display coordinates.
 * @param {any[]} marks
 * @param {Point} displayPt
 * @param {MarkSpace} space
 * @returns {number}
 */
export function hitEditableMark(marks, displayPt, space) {
  for (let i = marks.length - 1; i >= 0; i--) {
    const mark = marks[i];
    if (!isEditableMark(mark)) continue;
    if (markHandlers[mark.tool].hit(mark, displayPt, space)) return i;
  }
  return -1;
}

/**
 * @param {any} base
 * @param {Point} deltaDisplay
 * @param {MarkSpace} space
 */
export function moveMark(base, deltaDisplay, space) {
  if (!isEditableMark(base)) return base;
  return markHandlers[base.tool].move(base, deltaDisplay, space);
}

/**
 * @param {any} base
 * @param {MarkHandle} handle
 * @param {Point} deltaDisplay
 * @param {MarkSpace} space
 */
export function resizeMark(base, handle, deltaDisplay, space) {
  if (!isEditableMark(base)) return base;
  return markHandlers[base.tool].resize(base, handle, deltaDisplay, space);
}

/**
 * @param {MarkHandle} handle
 * @param {boolean} [dragging]
 */
export function markHandleCursor(handle, dragging = false) {
  if (handle === 'start' || handle === 'end') return dragging ? 'grabbing' : 'grab';
  return handle + '-resize';
}
