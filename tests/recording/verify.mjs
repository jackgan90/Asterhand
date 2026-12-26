// Recheck saved measurements without opening any capture devices or running an encoder.
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

export function verify({mode, rows, gpu}) {
    assert(['--synthetic', '--desktop', '--desktop-audio'].includes(mode));
    const live = mode !== '--synthetic';
    const all = kind => rows.filter(row => row.kind === kind);
    const cases = all(live ? 'case' : 'check');
    const size = live ? 12 : 6;
    assert.equal(cases.length, size, 'incomplete matrix');
    assert.equal(all('skip').length, 0, 'skipped display size');
    for (const source of live ? ['WGC', 'DXGI'] : [undefined]) {
        for (const width of [1920, 3840]) {
            for (const fps of [30, 60, 120]) {
                assert(cases.some(c => c.source === source && c.width === width && (c.rate ?? c.fps) === fps),
                    `missing ${source ?? 'pattern'} ${width} @ ${fps}`);
            }
        }
    }
    assert.equal(all('readback').length, size, 'incomplete MP4 readback');
    assert.equal(all('decode').length, size);
    assert.equal(all('encoder').length, live ? size : size + 1);
    assert.equal(all('mux').length, all('encoder').length);
    assert(all('encoder').every(r => r.hardware_url === 1 && r.d3d11 === 1), 'D3D11 hardware encoder not verified');
    assert(all('mux').every(r => r.encoded > 0 && r.encoded === r.submitted));
    for (const [i, row] of all('readback').entries()) {
        assert.equal(row.frames, live ? 2 * cases[i].rate : 60);
        assert.equal(row.frames, all('mux')[i + (live ? 0 : 1)].encoded);
        assert.equal(row.timestamp_errors, 0);
        assert.equal(all('decode')[i].surface_width, cases[i].width);
        assert.equal(all('decode')[i].under_control_green, 1, 'green patch missing after decode');
    }
    if (!live) {
        const result = all('pattern_validation')[0];
        assert(result, 'missing decoded test pattern validation');
        assert.equal(all('mux')[0].encoded, 120);
        assert.equal(Number(result.gif_frames), 30);
        assert.equal(result.offsets_ms.length, 2);
        assert(result.offsets_ms.every(v => Math.abs(v) < 20));
        console.log('Synthetic checks passed.', result);
        return;
    }
    assert.deepEqual(all('control').map(r => r.source).sort(), ['DXGI', 'WGC']);
    assert(all('control').every(r => r.affinity && r.before_pink && r.after_green), 'control test inconclusive');
    if (all('display')[0].hdr) assert(all('control').every(r => r.fp16), 'missing HDR floating point input');
    const cursor = all('cursor').find(r => r.source === 'WGC');
    if (!cursor?.stationary || !cursor.toggle_pixels || cursor.unstable_pixels) {
        console.warn('WGC cursor comparison inconclusive.');
    }
    assert.deepEqual(all('audio').map(r => r.endpoint).sort(), mode === '--desktop-audio' ? ['loopback', 'mic'] : []);
    assert(all('audio').every(r => r.packets > 0 && r.bad_timestamps === 0 && r.gaps === 0),
        'missing audio packets, gaps or bad timestamps');
    const timing = all('timing');
    assert.equal(timing.length, size);
    const summary = cases.map(({source, height, rate}, i) => {
        const t = timing[i];
        assert(t.fresh > 0 && t.repeat >= 0 && t.fresh + t.repeat === 2 * rate);
        assert(Math.abs(t.fresh_fps - 1000 * t.fresh / t.elapsed_ms) < .01);
        return {source, height, rate, fresh_fps: t.fresh_fps, repeat: t.repeat,
            repeat_pct: Number((100 * t.repeat / (2 * rate)).toFixed(2)), max_repeat: t.max_repeat,
            late: t.late, p95_submit_ms: t.p95_submit_ms};
    });
    console.table(summary);
    for (const device of new Set(gpu.map(g => g.index))) {
        const values = gpu.filter(g => g.index === device && Number.isFinite(g.usage)).map(g => g.usage);
        if (values.length) console.log(`Whole GPU ${device} usage: ${Math.min(...values)}–${Math.max(...values)}%`);
    }
    console.log('MP4 and control patch checks passed.');
    const affected = summary.filter(t => t.repeat || t.late);
    if (affected.length) console.warn(`Review cadence: ${affected.length}/${size} cases with reused frames or late submissions.`);
}

if (import.meta.main) {
    const files = process.argv.slice(2);
    if (!files.length) throw Error('Expected one or more results.json paths');
    for (const file of files) {
        console.log(file);
        verify(JSON.parse(readFileSync(file, 'utf8')));
    }
}
