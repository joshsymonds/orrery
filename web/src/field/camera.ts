import type { JSX } from "preact";
import { useLayoutEffect, useRef, useState } from "preact/hooks";

import { cellAt } from "./grid";
import { readCamera, saveCamera } from "./places";
import type { Square } from "./types";

type Pointer = JSX.TargetedPointerEvent<HTMLDivElement>;
interface Gesture {
  pointer: number;
  button: HTMLButtonElement | null;
  rect: DOMRect;
  start: Square;
  camera: Square;
  moved: boolean;
  released: boolean;
}

export function useCamera(scope: string, project: string, picking: boolean, inert = false) {
  const viewport = useRef<HTMLDivElement>(null);
  const gesture = useRef<Gesture>();
  const layout = useRef<{ width: number; height: number }>();
  const [size, setSize] = useState({ width: 0, height: 0 });
  const [camera, setCamera] = useState(() => readCamera(scope, project));
  const [hover, setHover] = useState<Square>();

  function reset() {
    gesture.current = undefined;
    setHover(undefined);
  }

  useLayoutEffect(() => {
    const el = viewport.current!;
    function measure() {
      reset();
      const next = { width: el.clientWidth, height: el.clientHeight };
      // Choose the contact arrangement at first layout. Resizing changes
      // the visible area of the world, never the contacts' coordinates.
      if (next.width && next.height) layout.current ??= next;
      setSize(next);
    }
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    window.addEventListener("blur", reset);
    window.addEventListener("resize", reset);
    return () => {
      observer.disconnect();
      window.removeEventListener("blur", reset);
      window.removeEventListener("resize", reset);
    };
  }, [picking, inert]);

  function center(point: Square) {
    reset();
    setCamera(point);
    saveCamera(scope, project, point);
  }

  function pan(e: Pointer, drag: Gesture) {
    const dx = e.clientX - drag.start.x;
    const dy = e.clientY - drag.start.y;
    if (!drag.moved && Math.hypot(dx, dy) < 6) return;
    // Keep receiving moves if the originating marker goes off screen.
    if (!drag.moved && drag.button && e.type === "pointermove") e.currentTarget.setPointerCapture(e.pointerId);
    drag.moved = true;
    const next = { x: drag.camera.x - dx, y: drag.camera.y - dy };
    setCamera(next);
    return next;
  }

  const handlers = {
    onPointerDown(e: Pointer) {
      reset();
      if (!e.isPrimary || e.button !== 0) return;
      const button = (e.target as Element).closest("button");
      (button ?? e.currentTarget).setPointerCapture(e.pointerId);
      gesture.current = {
        button, pointer: e.pointerId, rect: e.currentTarget.getBoundingClientRect(),
        start: { x: e.clientX, y: e.clientY }, camera, moved: false, released: false,
      };
    },
    onPointerMove(e: Pointer) {
      const drag = gesture.current;
      if (drag && !drag.released) {
        if (drag.pointer === e.pointerId) pan(e, drag);
      } else if (e.pointerType === "mouse") {
        const next = (e.target as Element).closest("button") ? undefined
          : cellAt(e.currentTarget.getBoundingClientRect(), camera, e.clientX, e.clientY);
        if (next?.x !== hover?.x || next?.y !== hover?.y) setHover(next);
      }
    },
    onPointerUp(e: Pointer) {
      const drag = gesture.current;
      if (!drag || e.pointerId !== drag.pointer) return;
      const next = pan(e, drag);
      drag.released = true;
      if (next) saveCamera(scope, project, next);
    },
    onLostPointerCapture(e: Pointer) {
      if (e.currentTarget.hasPointerCapture(e.pointerId)) return;
      if (!gesture.current?.released) reset();
    },
    onPointerCancel: reset,
    onPointerLeave: () => setHover(undefined),
    onContextMenu: reset,
  };

  // Consume the click after pointerup so a synthetic touch click can't activate
  // the newly mounted starter or marker. Keyboard button activation has no drag.
  function tap(e: JSX.TargetedMouseEvent<HTMLDivElement>) {
    const drag = gesture.current;
    reset();
    if (!drag?.released || drag.moved) return;
    if ((e.target as Element).closest("button") !== drag.button) return;
    const rect = e.currentTarget.getBoundingClientRect();
    if (rect.left !== drag.rect.left || rect.top !== drag.rect.top ||
        rect.width !== drag.rect.width || rect.height !== drag.rect.height) return;
    return cellAt(rect, drag.camera, e.clientX, e.clientY);
  }

  const origin = { x: size.width / 2 - camera.x, y: size.height / 2 - camera.y };
  return { viewport, size, layout: layout.current ?? size, camera, center, handlers, tap, origin, hover };
}
