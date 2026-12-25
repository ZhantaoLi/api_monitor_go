// Optical Liquid Glass Effect (QuartzCore-inspired SVG refraction + chromatic dispersion)
// Preserves real DOM backdrop refraction while borrowing supercircle bevel geometry,
// radial arc glass profile, RGB prism aberration, dynamic rim specular, and spring physics.

(function () {
  'use strict';

  if (window.liquidGlass && typeof window.liquidGlass.destroy === 'function') {
    window.liquidGlass.destroy();
  }

  const SVG_NS = 'http://www.w3.org/2000/svg';
  const XLINK_NS = 'http://www.w3.org/1999/xlink';

  function clamp(v, lo, hi) {
    return v < lo ? lo : v > hi ? hi : v;
  }

  function generateId() {
    return 'lg-' + Math.random().toString(36).slice(2, 10);
  }

  // Detect whether the browser supports SVG filter references inside CSS backdrop-filter.
  // Chromium supports it natively; Firefox/Safari fall back cleanly to frosted glass + rim specular.
  function supportsSVGBackdropFilter() {
    const ua = navigator.userAgent || '';
    const isChromium = /Chrome|Chromium|Edg|OPR|Brave/i.test(ua) && !/Firefox|Seamonkey/i.test(ua);
    const supportsProp =
      typeof CSS !== 'undefined' &&
      typeof CSS.supports === 'function' &&
      (CSS.supports('backdrop-filter', 'blur(1px)') || CSS.supports('-webkit-backdrop-filter', 'blur(1px)'));
    return isChromium && supportsProp;
  }

  // Apple continuous-curvature supercircle rounded-rect SDF (adapted from QuartzCore formula).
  // qx, qy are non-negative distances from center; returns < 0 inside, 0 on boundary, > 0 outside.
  function appleSupercircleSDF(qx, qy, halfW, halfH, radius) {
    const minHalf = Math.min(halfW, halfH);
    const r = Math.min(Math.max(radius, 1), minHalf);
    const eff = r * 1.528665;
    const dx = qx - halfW + eff;
    const dy = qy - halfH + eff;
    const px = dx > 0 ? dx / Math.max(eff, 1e-4) : 0;
    const py = dy > 0 ? dy / Math.max(eff, 1e-4) : 0;

    const lenP = Math.hypot(px, py);
    const mx = Math.max(px, py);
    const mn = Math.min(px, py);
    const ratio = mx > 0 ? clamp(mn / mx, 0, 1) : 0;

    let poly = 3.156009912 - ratio * 0.926054001;
    poly = poly * ratio - 3.641220093;
    poly = poly * ratio + 1.268030047;
    poly = poly * ratio + 0.268530995;

    const denom = 1.0 - ratio * ratio * clamp(lenP, 0, 1) * poly;
    const dSuper = lenP + 1.0 - 1.0 / Math.max(denom, 1e-4);

    const cx = Math.max(0, px * 1.528665 - 0.528665);
    const cy = Math.max(0, py * 1.528665 - 0.528665);
    const dCirc = Math.hypot(cx, cy) * 0.654165566 + 0.345834434;

    const k = clamp((1.528665 - minHalf / Math.max(r, 1e-4)) * 1.891557217, 0, 1);
    const blend = dSuper + (dCirc - dSuper) * k;
    const cornerOff = eff + (r - eff) * k;
    const inside = Math.min(Math.max(qx - halfW + cornerOff, qy - halfH + cornerOff), 0);
    return inside + eff * (blend - 1.0);
  }

  // Circular-arc bevel refraction profile from QuartzCore glass_background_all_lpf:
  // Peaks cleanly along the rim and flattens to 0 across the flat interior so text stays sharp.
  function glassProfile(negD, bevelHeight, amount) {
    if (negD <= 0 || bevelHeight <= 0) return 0;
    const t = clamp(negD / bevelHeight, 0, 1);
    const arc = Math.sqrt(Math.max(0, t * (2.0 - t)));
    return amount * (1.0 - arc);
  }

  // Build an SVG <filter> with R/G/B separated displacement maps for subtle prism chromatic aberration.
  function createGlassFilterSVG(id, width, height, chromaticSpread) {
    const svg = document.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('xmlns', SVG_NS);
    svg.setAttribute('width', '0');
    svg.setAttribute('height', '0');
    svg.setAttribute('aria-hidden', 'true');
    svg.style.cssText = 'position:fixed;top:0;left:0;width:0;height:0;pointer-events:none;z-index:-1;';

    const defs = document.createElementNS(SVG_NS, 'defs');
    const filter = document.createElementNS(SVG_NS, 'filter');
    filter.setAttribute('id', `${id}_filter`);
    filter.setAttribute('filterUnits', 'userSpaceOnUse');
    filter.setAttribute('color-interpolation-filters', 'sRGB');
    filter.setAttribute('x', '0');
    filter.setAttribute('y', '0');
    filter.setAttribute('width', String(width));
    filter.setAttribute('height', String(height));

    const feImage = document.createElementNS(SVG_NS, 'feImage');
    feImage.setAttribute('id', `${id}_map`);
    feImage.setAttribute('result', 'dispMap');
    feImage.setAttribute('x', '0');
    feImage.setAttribute('y', '0');
    feImage.setAttribute('width', String(width));
    feImage.setAttribute('height', String(height));
    feImage.setAttribute('preserveAspectRatio', 'none');
    filter.appendChild(feImage);

    const dispMaps = {};
    if (chromaticSpread > 0.001) {
      const channels = [
        { key: 'r', matrix: '1 0 0 0 0  0 0 0 0 0  0 0 0 0 0  0 0 0 1 0' },
        { key: 'g', matrix: '0 0 0 0 0  0 1 0 0 0  0 0 0 0 0  0 0 0 1 0' },
        { key: 'b', matrix: '0 0 0 0 0  0 0 0 0 0  0 0 1 0 0  0 0 0 1 0' }
      ];
      for (const ch of channels) {
        const dm = document.createElementNS(SVG_NS, 'feDisplacementMap');
        dm.setAttribute('in', 'SourceGraphic');
        dm.setAttribute('in2', 'dispMap');
        dm.setAttribute('xChannelSelector', 'R');
        dm.setAttribute('yChannelSelector', 'G');
        dm.setAttribute('result', `disp_${ch.key}`);
        filter.appendChild(dm);
        dispMaps[ch.key] = dm;

        const cm = document.createElementNS(SVG_NS, 'feColorMatrix');
        cm.setAttribute('in', `disp_${ch.key}`);
        cm.setAttribute('type', 'matrix');
        cm.setAttribute('values', ch.matrix);
        cm.setAttribute('result', `ch_${ch.key}`);
        filter.appendChild(cm);
      }

      // Channels are strictly orthogonal, so screen blend losslessly reconstructs (R, G, B, 1).
      const blendRG = document.createElementNS(SVG_NS, 'feBlend');
      blendRG.setAttribute('in', 'ch_r');
      blendRG.setAttribute('in2', 'ch_g');
      blendRG.setAttribute('mode', 'screen');
      blendRG.setAttribute('result', 'ch_rg');
      filter.appendChild(blendRG);

      const blendRGB = document.createElementNS(SVG_NS, 'feBlend');
      blendRGB.setAttribute('in', 'ch_rg');
      blendRGB.setAttribute('in2', 'ch_b');
      blendRGB.setAttribute('mode', 'screen');
      filter.appendChild(blendRGB);
    } else {
      const dm = document.createElementNS(SVG_NS, 'feDisplacementMap');
      dm.setAttribute('in', 'SourceGraphic');
      dm.setAttribute('in2', 'dispMap');
      dm.setAttribute('xChannelSelector', 'R');
      dm.setAttribute('yChannelSelector', 'G');
      filter.appendChild(dm);
      dispMaps.g = dm;
    }

    defs.appendChild(filter);
    svg.appendChild(defs);

    return { svg, filter, feImage, dispMaps, chromaticSpread };
  }

  // Generate a smooth normal-directed bevel displacement map on an offscreen canvas.
  function renderBevelDisplacementMap(canvas, ctx, opts) {
    const w = Math.max(2, Math.round(opts.width));
    const h = Math.max(2, Math.round(opts.height));
    const halfW = w * 0.5;
    const halfH = h * 0.5;
    const radius = Math.min(opts.radius, halfW, halfH);
    const bevelHeight = Math.min(opts.bevelHeight, Math.min(halfW, halfH) * 0.85);
    const refractAmount = opts.refractAmount;

    canvas.width = w;
    canvas.height = h;

    const raw = new Float32Array(w * h * 2);
    let maxAbs = 0;
    const eps = 0.75;

    for (let y = 0; y < h; y++) {
      const py = y + 0.5 - halfH;
      const ay = Math.abs(py);
      for (let x = 0; x < w; x++) {
        const px = x + 0.5 - halfW;
        const ax = Math.abs(px);
        const d = appleSupercircleSDF(ax, ay, halfW, halfH, radius);

        let dx = 0;
        let dy = 0;
        if (d < 0 && -d < bevelHeight) {
          const negD = -d;
          const mag = glassProfile(negD, bevelHeight, refractAmount);
          if (mag > 0.01) {
            const gx =
              appleSupercircleSDF(Math.abs(px + eps), ay, halfW, halfH, radius) -
              appleSupercircleSDF(Math.abs(px - eps), ay, halfW, halfH, radius);
            const gy =
              appleSupercircleSDF(ax, Math.abs(py + eps), halfW, halfH, radius) -
              appleSupercircleSDF(ax, Math.abs(py - eps), halfW, halfH, radius);
            const gl = Math.hypot(gx, gy);
            if (gl > 1e-5) {
              // Edge feather avoids harsh 1px sampling spikes right on the outer boundary.
              const edgeFade = clamp(negD / 1.5, 0, 1);
              dx = -(gx / gl) * mag * edgeFade;
              dy = -(gy / gl) * mag * edgeFade;
              const absX = Math.abs(dx);
              const absY = Math.abs(dy);
              if (absX > maxAbs) maxAbs = absX;
              if (absY > maxAbs) maxAbs = absY;
            }
          }
        }

        const idx = (y * w + x) * 2;
        raw[idx] = dx;
        raw[idx + 1] = dy;
      }
    }

    // feDisplacementMap applies: offset = scale * (channel - 0.5), where channel in [0, 1].
    // Using scale = 2 * maxAbs maps [-maxAbs, +maxAbs] onto [0, 255] without clipping.
    const scale = maxAbs > 0.01 ? maxAbs * 2.0 : 1.0;
    const img = ctx.createImageData(w, h);
    const data = img.data;

    for (let i = 0, j = 0; i < data.length; i += 4, j += 2) {
      data[i] = Math.round(clamp(0.5 + raw[j] / scale, 0, 1) * 255);
      data[i + 1] = Math.round(clamp(0.5 + raw[j + 1] / scale, 0, 1) * 255);
      data[i + 2] = 128;
      data[i + 3] = 255;
    }

    ctx.putImageData(img, 0, 0);
    return { dataURL: canvas.toDataURL('image/png'), scale };
  }

  function applyFilterMap(filterBundle, width, height, mapResult) {
    const wStr = String(Math.round(width));
    const hStr = String(Math.round(height));
    filterBundle.filter.setAttribute('width', wStr);
    filterBundle.filter.setAttribute('height', hStr);
    filterBundle.feImage.setAttribute('width', wStr);
    filterBundle.feImage.setAttribute('height', hStr);
    filterBundle.feImage.setAttributeNS(XLINK_NS, 'href', mapResult.dataURL);
    filterBundle.feImage.setAttribute('href', mapResult.dataURL);

    const spread = filterBundle.chromaticSpread;
    if (spread > 0.001) {
      filterBundle.dispMaps.r.setAttribute('scale', (mapResult.scale * (1 + spread)).toFixed(2));
      filterBundle.dispMaps.g.setAttribute('scale', mapResult.scale.toFixed(2));
      filterBundle.dispMaps.b.setAttribute('scale', (mapResult.scale * (1 - spread)).toFixed(2));
    } else {
      filterBundle.dispMaps.g.setAttribute('scale', mapResult.scale.toFixed(2));
    }
  }

  // ==========================================
  // 1. DRAGGABLE QUARTZCORE-STYLE GLASS LENS
  // ==========================================
  class LiquidGlassLens {
    constructor(options = {}) {
      this.baseWidth = options.width || 210;
      this.baseHeight = options.height || 128;
      this.scaleFactor = 1.0;
      this.offset = 12;
      this.id = generateId();
      this.useSVGFilter = supportsSVGBackdropFilter();

      this.pos = { x: 0, y: 0, tx: 0, ty: 0, vx: 0, vy: 0 };
      this.dragging = false;
      this.pointerId = null;
      this.dragOffset = { x: 0, y: 0 };
      this.rafId = null;
      this.lastFrameTime = 0;
      this.listeners = [];

      this.createElements();
      this.centerPosition();
      this.rebuildMap();
      this.bindEvents();
    }

    get width() {
      return Math.round(this.baseWidth * this.scaleFactor);
    }

    get height() {
      return Math.round(this.baseHeight * this.scaleFactor);
    }

    createElements() {
      this.container = document.createElement('div');
      this.container.className = 'lg-floating-lens';
      this.container.style.width = `${this.width}px`;
      this.container.style.height = `${this.height}px`;
      this.container.style.borderRadius = `${Math.round(Math.min(this.width, this.height) * 0.44)}px`;
      this.container.setAttribute('title', 'Drag to move · Scroll to resize · Double-click to reset');

      // Dynamic rim specular highlight layer (angle updated smoothly on pointer move).
      this.rim = document.createElement('div');
      this.rim.className = 'lg-floating-lens-rim';
      this.container.appendChild(this.rim);

      if (this.useSVGFilter) {
        this.filterBundle = createGlassFilterSVG(this.id, this.width, this.height, 0.13);
        const backdropValue = `url(#${this.id}_filter) blur(0.6px) brightness(1.06) saturate(1.18)`;
        this.container.style.backdropFilter = backdropValue;
        this.container.style.webkitBackdropFilter = backdropValue;
      } else {
        const fallbackValue = 'blur(10px) brightness(1.06) saturate(1.5)';
        this.container.style.backdropFilter = fallbackValue;
        this.container.style.webkitBackdropFilter = fallbackValue;
      }

      this.canvas = document.createElement('canvas');
      this.ctx = this.canvas.getContext('2d');
    }

    constrainPosition(x, y) {
      const minX = this.offset;
      const maxX = Math.max(minX, window.innerWidth - this.width - this.offset);
      const minY = this.offset;
      const maxY = Math.max(minY, window.innerHeight - this.height - this.offset);
      return {
        x: clamp(x, minX, maxX),
        y: clamp(y, minY, maxY)
      };
    }

    centerPosition() {
      const c = this.constrainPosition(
        (window.innerWidth - this.width) * 0.5,
        (window.innerHeight - this.height) * 0.5
      );
      this.pos.x = this.pos.tx = c.x;
      this.pos.y = this.pos.ty = c.y;
      this.pos.vx = 0;
      this.pos.vy = 0;
      this.applyTransform(1, 1);
    }

    applyTransform(sx, sy) {
      this.container.style.transform = `translate3d(${this.pos.x.toFixed(2)}px, ${this.pos.y.toFixed(2)}px, 0) scale(${sx.toFixed(4)}, ${sy.toFixed(4)})`;
    }

    rebuildMap() {
      const w = this.width;
      const h = this.height;
      const radius = Math.round(Math.min(w, h) * 0.44);
      this.container.style.width = `${w}px`;
      this.container.style.height = `${h}px`;
      this.container.style.borderRadius = `${radius}px`;

      if (!this.useSVGFilter || !this.filterBundle) return;

      const bevelHeight = Math.max(14, Math.round(Math.min(w, h) * 0.28));
      const refractAmount = Math.max(12, Math.round(Math.min(w, h) * 0.24));
      const result = renderBevelDisplacementMap(this.canvas, this.ctx, {
        width: w,
        height: h,
        radius,
        bevelHeight,
        refractAmount
      });
      applyFilterMap(this.filterBundle, w, h, result);
    }

    startSpringLoop() {
      if (this.rafId !== null) return;
      this.lastFrameTime = performance.now();
      const tick = (now) => {
        const dt = Math.min(0.033, Math.max(0.001, (now - this.lastFrameTime) * 0.001));
        this.lastFrameTime = now;

        const stiffness = 220;
        const damping = 22;
        const ax = (this.pos.tx - this.pos.x) * stiffness - this.pos.vx * damping;
        const ay = (this.pos.ty - this.pos.y) * stiffness - this.pos.vy * damping;
        this.pos.vx += ax * dt;
        this.pos.vy += ay * dt;
        this.pos.x += this.pos.vx * dt;
        this.pos.y += this.pos.vy * dt;

        // Subtle velocity-driven liquid stretch during drag
        const vxNorm = clamp(Math.abs(this.pos.vx) / 2200, 0, 0.1);
        const vyNorm = clamp(Math.abs(this.pos.vy) / 2200, 0, 0.1);
        const sx = 1 + vxNorm - vyNorm * 0.45;
        const sy = 1 + vyNorm - vxNorm * 0.45;
        this.applyTransform(sx, sy);

        const settled =
          !this.dragging &&
          Math.abs(this.pos.tx - this.pos.x) < 0.08 &&
          Math.abs(this.pos.ty - this.pos.y) < 0.08 &&
          Math.abs(this.pos.vx) < 0.4 &&
          Math.abs(this.pos.vy) < 0.4;

        if (settled) {
          this.pos.x = this.pos.tx;
          this.pos.y = this.pos.ty;
          this.pos.vx = 0;
          this.pos.vy = 0;
          this.applyTransform(1, 1);
          this.rafId = null;
          return;
        }
        this.rafId = requestAnimationFrame(tick);
      };
      this.rafId = requestAnimationFrame(tick);
    }

    addListener(target, type, handler, options) {
      target.addEventListener(type, handler, options);
      this.listeners.push({ target, type, handler, options });
    }

    bindEvents() {
      this.addListener(this.container, 'pointerdown', (e) => {
        if (e.button !== 0 && e.pointerType === 'mouse') return;
        this.dragging = true;
        this.pointerId = e.pointerId;
        this.container.classList.add('dragging');
        this.dragOffset.x = e.clientX - this.pos.x;
        this.dragOffset.y = e.clientY - this.pos.y;
        try {
          this.container.setPointerCapture(e.pointerId);
        } catch (_) {}
        this.startSpringLoop();
        e.preventDefault();
      });

      this._angleRaf = null;
      this._pendingAngleEvent = null;
      this.addListener(window, 'pointermove', (e) => {
        if (this.dragging && (this.pointerId === null || e.pointerId === this.pointerId)) {
          const c = this.constrainPosition(
            e.clientX - this.dragOffset.x,
            e.clientY - this.dragOffset.y
          );
          this.pos.tx = c.x;
          this.pos.ty = c.y;
          this.startSpringLoop();
        }

        this._pendingAngleEvent = { clientX: e.clientX, clientY: e.clientY };
        if (this._angleRaf === null) {
          this._angleRaf = requestAnimationFrame(() => {
            this._angleRaf = null;
            const ev = this._pendingAngleEvent;
            if (!ev || !this.container) return;
            const cx = this.pos.x + this.width * 0.5;
            const cy = this.pos.y + this.height * 0.5;
            const angleDeg = (Math.atan2(ev.clientY - cy, ev.clientX - cx) * 180) / Math.PI + 90;
            this.container.style.setProperty('--lg-angle', `${angleDeg.toFixed(1)}deg`);
          });
        }
      }, { passive: true });

      const stopDrag = (e) => {
        if (!this.dragging) return;
        if (this.pointerId !== null && e.pointerId !== undefined && e.pointerId !== this.pointerId) return;
        this.dragging = false;
        this.pointerId = null;
        this.container.classList.remove('dragging');
        this.startSpringLoop();
      };
      this.addListener(window, 'pointerup', stopDrag);
      this.addListener(window, 'pointercancel', stopDrag);

      this._wheelRaf = null;
      this.addListener(this.container, 'wheel', (e) => {
        e.preventDefault();
        const prevW = this.width;
        const prevH = this.height;
        const factor = e.deltaY < 0 ? 1.07 : 0.935;
        const nextScale = clamp(this.scaleFactor * factor, 0.68, 1.55);
        if (Math.abs(nextScale - this.scaleFactor) < 0.005) return;

        this.scaleFactor = nextScale;
        const dx = (prevW - this.width) * 0.5;
        const dy = (prevH - this.height) * 0.5;
        const c = this.constrainPosition(this.pos.tx + dx, this.pos.ty + dy);
        this.pos.x = this.pos.tx = c.x;
        this.pos.y = this.pos.ty = c.y;
        this.applyTransform(1, 1);
        if (this._wheelRaf === null) {
          this._wheelRaf = requestAnimationFrame(() => {
            this._wheelRaf = null;
            this.rebuildMap();
            this.applyTransform(1, 1);
          });
        }
      }, { passive: false });

      this.addListener(this.container, 'dblclick', () => {
        this.scaleFactor = 1.0;
        this.rebuildMap();
        const c = this.constrainPosition(
          (window.innerWidth - this.width) * 0.5,
          (window.innerHeight - this.height) * 0.5
        );
        this.pos.tx = c.x;
        this.pos.ty = c.y;
        this.startSpringLoop();
      });

      this.addListener(window, 'resize', () => {
        const c = this.constrainPosition(this.pos.tx, this.pos.ty);
        this.pos.x = this.pos.tx = c.x;
        this.pos.y = this.pos.ty = c.y;
        this.applyTransform(1, 1);
      });
    }

    appendTo(parent) {
      if (!parent) return;
      if (this.filterBundle) {
        parent.appendChild(this.filterBundle.svg);
      }
      parent.appendChild(this.container);
    }

    destroy() {
      if (this.rafId !== null) {
        cancelAnimationFrame(this.rafId);
        this.rafId = null;
      }
      if (this._angleRaf !== null) {
        cancelAnimationFrame(this._angleRaf);
        this._angleRaf = null;
      }
      if (this._wheelRaf !== null) {
        cancelAnimationFrame(this._wheelRaf);
        this._wheelRaf = null;
      }
      for (const item of this.listeners) {
        item.target.removeEventListener(item.type, item.handler, item.options);
      }
      this.listeners = [];
      if (this.filterBundle) {
        this.filterBundle.svg.remove();
      }
      this.container.remove();
      this.canvas.remove();
    }
  }

  // ==========================================
  // 2. STATIC UI ELEMENT LIQUID GLASS (.liquid-glass)
  // ==========================================
  class NativeLiquidGlass {
    constructor(element) {
      this.element = element;
      this.id = generateId();
      this.width = 0;
      this.height = 0;
      this.resizeTimer = null;
      this.useSVGFilter = supportsSVGBackdropFilter();

      if (this.useSVGFilter) {
        this.filterBundle = createGlassFilterSVG(this.id, 1, 1, 0.08);
        document.body.appendChild(this.filterBundle.svg);
        this.canvas = document.createElement('canvas');
        this.ctx = this.canvas.getContext('2d');
      }

      this.element.classList.add('lg-enhanced');
      this.updateBaseSize();

      this.observer = new ResizeObserver(() => {
        clearTimeout(this.resizeTimer);
        this.resizeTimer = setTimeout(() => this.updateBaseSize(), 60);
      });
      this.observer.observe(this.element);
    }

    updateBaseSize() {
      const rect = this.element.getBoundingClientRect();
      const w = Math.round(rect.width);
      const h = Math.round(rect.height);
      if (w < 4 || h < 4 || (w === this.width && h === this.height)) return;

      this.width = w;
      this.height = h;

      if (!this.useSVGFilter || !this.filterBundle) {
        const fallback = 'blur(12px) brightness(1.04) saturate(1.45)';
        this.element.style.setProperty('backdrop-filter', fallback, 'important');
        this.element.style.setProperty('-webkit-backdrop-filter', fallback, 'important');
        return;
      }

      const computedStyle = window.getComputedStyle(this.element);
      const radius = parseFloat(computedStyle.borderRadius) || 16;
      const bevelHeight = Math.min(20, Math.max(8, Math.round(Math.min(w, h) * 0.28)));
      const refractAmount = Math.min(18, Math.max(8, Math.round(bevelHeight * 0.9)));

      const result = renderBevelDisplacementMap(this.canvas, this.ctx, {
        width: w,
        height: h,
        radius,
        bevelHeight,
        refractAmount
      });
      applyFilterMap(this.filterBundle, w, h, result);

      const filterValue = `url(#${this.id}_filter) blur(0.8px) brightness(1.05) saturate(1.16)`;
      this.element.style.setProperty('backdrop-filter', filterValue, 'important');
      this.element.style.setProperty('-webkit-backdrop-filter', filterValue, 'important');
      this.element.style.setProperty('filter', 'none', 'important');
    }

    destroy() {
      clearTimeout(this.resizeTimer);
      if (this.observer) {
        this.observer.disconnect();
        this.observer = null;
      }
      this.element.classList.remove('lg-enhanced');
      if (this.filterBundle) {
        this.filterBundle.svg.remove();
      }
      if (this.canvas) {
        this.canvas.remove();
      }
    }
  }

  // --- INIT ---
  document.addEventListener('DOMContentLoaded', () => {
    const isEnabled = document.body.getAttribute('data-glass-enabled') !== 'false';
    if (!isEnabled) {
      return;
    }

    const shader = new LiquidGlassLens({
      width: 210,
      height: 128
    });
    shader.appendTo(document.body);

    const nativeInstances = [];
    document.querySelectorAll('.liquid-glass').forEach((el) => {
      nativeInstances.push(new NativeLiquidGlass(el));
    });

    window.liquidGlass = {
      shader,
      destroy() {
        shader.destroy();
        nativeInstances.forEach((inst) => inst.destroy());
        nativeInstances.length = 0;
      }
    };
  });
})();
