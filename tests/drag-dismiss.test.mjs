import test from 'node:test';
import assert from 'node:assert/strict';

import { attachDragDismiss } from '../core-service/internal/webassets/public/js/gestures.js';

function createFakeElement() {
    const listeners = new Map();
    return {
        style: { transform: '', transition: '' },
        addEventListener(type, fn) {
            if (!listeners.has(type)) listeners.set(type, new Set());
            listeners.get(type).add(fn);
        },
        removeEventListener(type, fn) {
            listeners.get(type)?.delete(fn);
        },
        emit(type, event) {
            for (const fn of listeners.get(type) || []) fn(event);
        },
    };
}

test('attachDragDismiss resets transform and transition after dismiss', async () => {
    const el = createFakeElement();
    let dismissed = 0;
    const detach = attachDragDismiss(el, {
        threshold: 100,
        onDismiss: () => {
            dismissed++;
        },
    });

    el.emit('pointerdown', { pointerType: 'touch', pointerId: 1, clientY: 100 });
    el.emit('pointermove', { pointerType: 'touch', pointerId: 1, clientY: 260 });
    assert.equal(el.style.transform, 'translateY(160px)');
    el.emit('pointerup', { pointerType: 'touch', pointerId: 1, clientY: 260 });
    assert.equal(el.style.transform, 'translateY(100vh)');

    await new Promise((r) => setTimeout(r, 220));
    assert.equal(dismissed, 1);
    assert.equal(el.style.transform, '');
    assert.equal(el.style.transition, '');
    detach();
});

test('attachDragDismiss snaps back below threshold', () => {
    const el = createFakeElement();
    let dismissed = 0;
    const detach = attachDragDismiss(el, {
        threshold: 100,
        onDismiss: () => {
            dismissed++;
        },
    });

    el.emit('pointerdown', { pointerType: 'touch', pointerId: 2, clientY: 100 });
    el.emit('pointermove', { pointerType: 'touch', pointerId: 2, clientY: 150 });
    el.emit('pointerup', { pointerType: 'touch', pointerId: 2, clientY: 150 });
    assert.equal(el.style.transform, '');
    assert.equal(dismissed, 0);
    detach();
});
