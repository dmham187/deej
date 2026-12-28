/* deej settings page. Plain JavaScript, no build step, no external resources.
 * Everything shown comes from the locale files through t(); data from the server is only ever inserted as text.
 */
(function () {
  'use strict';

  var t = i18n.t;

  var MAX_SLIDERS = 32;
  var MAX_CONTROLLER_SLIDERS = 8;

  // the name of the field in validation errors (built, so that it isn't mistaken for a text key)
  var PINS_FIELD = ['controller', 'pins'].join('.');
  var PING_INTERVAL_MS = 60 * 1000;

  // keys of the targets deej knows by name. Anything else is shown as typed
  var SPECIAL_LABELS = {
    'master': 'target.master',
    'mic': 'target.mic',
    'system': 'target.system',
    'deej.current': 'target.current',
    'deej.unmapped': 'target.unmapped'
  };

  var STATE_LABELS = {
    connected: 'state.connected',
    connecting: 'state.connecting',
    disconnected: 'state.disconnected'
  };

  var WIZARD_PROMPTS = {
    starting: 'calibration.prompt_starting',
    move_100: 'calibration.prompt_100',
    move_50: 'calibration.prompt_50',
    move_0: 'calibration.prompt_0'
  };

  // how the page shows the controller's settings state: the dot's class and the text
  var CONTROLLER_STATES = {
    ready: { dot: 'ready', text: 'controller.state_ready' },
    applying: { dot: 'applying', text: 'controller.state_applying' },
    error: { dot: 'error', text: 'controller.state_error' },
    legacy: { dot: '', text: 'controller.state_legacy' }
  };

  var CONTROLLER_ERRORS = {
    pins_invalid: 'controller.error_pins_invalid',
    set_invalid: 'controller.error_set_invalid',
    apply_timeout: 'controller.error_apply_timeout',
    caps_malformed: 'controller.error_caps_malformed'
  };

  var state = {
    controller: { state: 'unknown', supported: false, allowed_pins: [], max_sliders: 0, applied_pins: [] },
    calibrationHint: false,
    info: null,
    revision: null,        // revision of config.yaml that the baseline is from
    baseline: null,        // form model as loaded from the file
    form: null,            // form model being edited
    targets: { special: [], processes: [], devices: [] },
    ports: [],
    portsError: '',
    conn: { state: 'connecting' },
    cal: { available: true, running: false, calibrated: [] },
    autostart: { enabled: false, supported: true },
    portOther: false,      // the port selector is on "Other..."
    detected: 0,           // sliders seen on the wire
    manualSliders: 0,
    live: null,            // latest { raw, percent }
    fieldErrors: [],
    saving: false,
    serverGone: false
  };

  var token = '';
  var events = null;
  var liveBars = [];       // { fill, value, kind, index }
  var miniBars = {};       // slider index -> fill element
  var checkTimer = null;

  // ---------------------------------------------------------------- helpers

  function $(selector) {
    return document.querySelector(selector);
  }

  function h(tag, attrs, children) {
    var node = document.createElement(tag);

    Object.keys(attrs || {}).forEach(function (key) {
      var value = attrs[key];

      if (value === null || value === undefined || value === false) {
        return;
      }

      if (key === 'class') {
        node.className = value;
      } else if (key.slice(0, 2) === 'on') {
        node.addEventListener(key.slice(2), value);
      } else {
        node.setAttribute(key, value === true ? '' : value);
      }
    });

    [].concat(children === undefined ? [] : children).forEach(function (child) {
      if (child === null || child === undefined) {
        return;
      }

      node.appendChild(typeof child === 'string' ? document.createTextNode(child) : child);
    });

    return node;
  }

  function clear(node) {
    while (node.firstChild) {
      node.removeChild(node.firstChild);
    }
  }

  function clone(value) {
    return JSON.parse(JSON.stringify(value));
  }

  function setText(selector, text) {
    $(selector).textContent = text;
  }

  // ---------------------------------------------------------------- server access

  function ApiError(status, code, message, fields) {
    this.status = status;
    this.code = code;
    this.message = message;
    this.fields = fields || [];
  }

  function api(method, path, body) {
    var options = {
      method: method,
      cache: 'no-store',
      headers: { 'X-Deej-Token': token }
    };

    if (method !== 'GET') {
      options.headers['Content-Type'] = 'application/json';
      options.body = JSON.stringify(body === undefined ? {} : body);
    }

    return fetch('api/' + path, options).then(function (resp) {
      return resp.text().then(function (text) {
        var data = null;

        if (text) {
          try {
            data = JSON.parse(text);
          } catch (e) {
            data = null;
          }
        }

        if (!resp.ok) {
          var err = (data && data.error) || {};
          throw new ApiError(resp.status, err.code || 'internal', err.message || resp.statusText, err.fields);
        }

        return data;
      });
    }, function () {
      throw new ApiError(0, 'network', 'The deej settings server is not reachable.');
    });
  }

  // a server error as text: the translation of its code if there is one, else the English message
  function errorText(err) {
    var key = 'errors.' + err.code;
    return i18n.has(key) ? t(key, err.params) : (err.message || t('errors.internal'));
  }

  // ---------------------------------------------------------------- form model

  function settingsToForm(s) {
    var mapping = {};

    Object.keys(s.slider_mapping || {}).forEach(function (key) {
      mapping[String(parseInt(key, 10))] = s.slider_mapping[key].slice();
    });

    var curves = {};

    Object.keys(s.slider_curves || {}).forEach(function (key) {
      curves[String(parseInt(key, 10))] = s.slider_curves[key];
    });

    var auto = String(s.com_port).toLowerCase() === 'auto';

    return {
      mapping: mapping,
      invert: !!s.invert_sliders,
      portMode: auto ? 'auto' : 'fixed',
      port: auto ? '' : s.com_port,
      baud: String(s.baud_rate),
      noise: s.noise_reduction,
      usbIds: (s.usb_ids || []).join('\n'),
      reconnect: String(s.reconnect_max_interval_seconds),
      timeout: String(s.connection_timeout_seconds),
      pins: ((s.controller && s.controller.pins) || []).slice(),
      curve: s.volume_curve || 'linear',
      curveRange: String(s.volume_curve_range_db === undefined ? 20 : s.volume_curve_range_db),
      sliderCurves: curves
    };
  }

  function toInt(text, invalid) {
    var trimmed = String(text).trim();
    var n = Number(trimmed);

    return trimmed !== '' && Number.isInteger(n) ? n : invalid;
  }

  // a number from a text field, or invalid if it is not one (an empty field is not 0)
  function toNumber(text, invalid) {
    var trimmed = String(text).trim();
    var n = Number(trimmed);

    return trimmed !== '' && isFinite(n) ? n : invalid;
  }

  function formToSettings(f) {
    var mapping = {};

    Object.keys(f.mapping).forEach(function (key) {
      if (f.mapping[key].length) {
        mapping[key] = f.mapping[key];
      }
    });

    return {
      slider_mapping: mapping,
      invert_sliders: f.invert,
      com_port: f.portMode === 'auto' ? 'auto' : f.port.trim(),
      baud_rate: toInt(f.baud, 0),
      noise_reduction: f.noise,
      usb_ids: f.usbIds.split(/[\n,;]+/).map(function (s) { return s.trim(); }).filter(Boolean),
      reconnect_max_interval_seconds: toInt(f.reconnect, 0),
      connection_timeout_seconds: toInt(f.timeout, -1),
      controller: { pins: f.pins.slice() },
      volume_curve: f.curve,
      volume_curve_range_db: toNumber(f.curveRange, 0),
      slider_curves: Object.assign({}, f.sliderCurves)
    };
  }

  function isDirty() {
    if (!state.form || !state.baseline) {
      return false;
    }

    return JSON.stringify(formToSettings(state.form)) !== JSON.stringify(formToSettings(state.baseline));
  }

  // ---------------------------------------------------------------- banners

  function removeBanner(id) {
    var node = document.getElementById('banner-' + id);

    if (node) {
      node.parentNode.removeChild(node);
    }
  }

  function banner(id, kind, text, actions, dismissAfterMs) {
    removeBanner(id);

    var buttons = (actions || []).map(function (a) {
      return h('button', { type: 'button', class: 'btn small' + (a.primary ? ' primary' : ''), onclick: a.onClick }, a.label);
    });

    var node = h('div', { id: 'banner-' + id, class: 'banner ' + kind }, [
      h('span', {}, text),
      buttons.length ? h('span', { class: 'actions' }, buttons) : null
    ]);

    $('#banners').appendChild(node);

    if (dismissAfterMs) {
      setTimeout(function () { removeBanner(id); }, dismissAfterMs);
    }
  }

  // ---------------------------------------------------------------- field errors

  // which input a field error belongs to, and where its text goes
  function errorTargets(field) {
    if (field === 'baud_rate') { return { input: 'baud', text: 'err-baud_rate' }; }
    if (field === 'noise_reduction') { return { input: 'noise', text: 'err-noise_reduction' }; }
    if (field === 'reconnect_max_interval_seconds') { return { input: 'reconnect', text: 'err-reconnect_max_interval_seconds' }; }
    if (field === 'connection_timeout_seconds') { return { input: 'timeout', text: 'err-connection_timeout_seconds' }; }
    if (field.indexOf('usb_ids') === 0) { return { input: 'usb-ids', text: 'err-usb_ids' }; }

    var pinField = /^controller\.pins(?:\.(\d+))?$/.exec(field);

    if (pinField && pinField[1] === undefined) {
      return { input: 'ctl-count', text: 'err-controller_pins' };
    }

    if (pinField) {
      return { input: 'ctl-pin-' + pinField[1], text: 'err-ctl-pin-' + pinField[1] };
    }

    if (field === 'com_port') {
      return { input: state.form && state.form.portMode === 'fixed' ? 'port-manual' : 'portmode-auto', text: 'err-com_port' };
    }

    if (field === 'volume_curve') { return { input: 'curve', text: 'err-volume_curve' }; }
    if (field === 'volume_curve_range_db') { return { input: 'curve-range', text: 'err-volume_curve_range_db' }; }

    if (field.indexOf('slider_curves.') === 0) {
      var curveIndex = field.slice('slider_curves.'.length);
      return { input: 'curve-' + curveIndex, text: 'err-curve-' + curveIndex };
    }

    if (field.indexOf('slider_mapping.') === 0) {
      var index = field.slice('slider_mapping.'.length);
      return { input: 'in-' + index, text: 'err-slider-' + index };
    }

    return null;
  }

  function fieldErrorText(fe) {
    var key = 'errors.' + fe.code;
    return i18n.has(key) ? t(key, fe.params) : fe.message;
  }

  function applyFieldErrors() {
    renderCurve();

    document.querySelectorAll('.field-error').forEach(function (n) { n.textContent = ''; });
    document.querySelectorAll('[aria-invalid]').forEach(function (n) { n.removeAttribute('aria-invalid'); });

    var unplaced = [];

    state.fieldErrors.forEach(function (fe) {
      var where = errorTargets(fe.field);
      var textNode = where && document.getElementById(where.text);

      if (!textNode) {
        unplaced.push(fieldErrorText(fe));
        return;
      }

      textNode.textContent = textNode.textContent ? textNode.textContent + ' ' + fieldErrorText(fe) : fieldErrorText(fe);

      var input = document.getElementById(where.input);
      if (input) {
        input.setAttribute('aria-invalid', 'true');
      }
    });

    return unplaced;
  }

  function clearFieldError(prefix) {
    var before = state.fieldErrors.length;

    state.fieldErrors = state.fieldErrors.filter(function (fe) { return fe.field.indexOf(prefix) !== 0; });

    if (before !== state.fieldErrors.length) {
      applyFieldErrors();
      updateSaveBar();
    }
  }

  // ---------------------------------------------------------------- save bar

  function updateSaveBar() {
    var dirty = isDirty();
    var bar = $('#savebar');
    var errors = $('#save-errors');

    document.title = (dirty ? '• ' : '') + t('app.title');

    bar.hidden = !dirty && !state.fieldErrors.length;
    $('#save').disabled = state.saving || !dirty || state.serverGone;
    $('#discard').disabled = state.saving || !dirty;

    setText('#save-state', state.saving ? t('save.saving') : (dirty ? t('save.unsaved') : ''));

    clear(errors);

    if (state.fieldErrors.length) {
      var unplaced = applyFieldErrors();

      errors.appendChild(h('div', {}, t('save.errors_summary', { count: state.fieldErrors.length })));

      if (unplaced.length) {
        errors.appendChild(h('ul', {}, unplaced.map(function (text) { return h('li', {}, text); })));
      }

      errors.hidden = false;
    } else {
      errors.hidden = true;
    }
  }

  function onFormChanged(fieldPrefix) {
    if (fieldPrefix) {
      clearFieldError(fieldPrefix);
    }

    updateSaveBar();
  }

  function save() {
    if (state.saving || !isDirty()) {
      return;
    }

    state.saving = true;
    state.fieldErrors = [];
    updateSaveBar();

    var pinsBefore = state.baseline.pins.slice();

    api('PUT', 'settings', { settings: formToSettings(state.form), base_revision: state.revision }).then(function (res) {
      applyLoaded(res);

      // other pins or another number of sliders: the calibration was recorded for the old ones
      if (!sameList(pinsBefore, state.baseline.pins)) {
        state.calibrationHint = true;
        renderController();
      }

      removeBanner('external');
      banner('saved', 'info', t('banner.saved'), [], 4000);
    }, function (err) {
      if (err.code === 'validation_failed') {
        state.fieldErrors = err.fields.length ? err.fields : [{ field: '', code: err.code, message: err.message }];
      } else if (err.code === 'config_changed') {
        checkExternal(true);
      } else {
        state.fieldErrors = [{ field: '', code: err.code, message: err.message }];
      }
    }).then(function () {
      state.saving = false;
      renderController();
      updateSaveBar();
    });
  }

  function discard() {
    state.form = clone(state.baseline);
    state.fieldErrors = [];
    syncInputs();
    renderSliders();
    renderController();
    updateSaveBar();
  }

  function sameList(a, b) {
    return a.length === b.length && a.every(function (value, i) { return value === b[i]; });
  }

  // puts a settings response into the baseline and the form
  function applyLoaded(res) {
    state.revision = res.revision;
    state.baseline = settingsToForm(res.settings);
    state.form = clone(state.baseline);
    state.fieldErrors = [];

    $('#advanced').open = $('#advanced').open || state.form.usbIds !== '';

    syncInputs();
    renderSliders();
    renderPorts();
    renderController();
    updateSaveBar();
  }

  // ---------------------------------------------------------------- external changes of config.yaml

  function checkExternal(force) {
    return api('GET', 'settings').then(function (res) {
      if (res.revision === state.revision && !force) {
        return;
      }

      removeBanner('config-error');

      if (!isDirty() && !force) {
        applyLoaded(res);
        banner('external', 'info', t('banner.reloaded'), [], 6000);
        return;
      }

      banner('external', 'warn', t(force ? 'banner.conflict' : 'banner.external_dirty'), [
        {
          label: t('banner.load_file'),
          onClick: function () {
            applyLoaded(res);
            removeBanner('external');
          }
        },
        {
          label: t('banner.keep_mine'),
          primary: true,
          onClick: function () {
            state.revision = res.revision;
            state.baseline = settingsToForm(res.settings);
            removeBanner('external');
            updateSaveBar();
          }
        }
      ]);
    }, function (err) {
      banner('config-error', 'error', errorText(err));
    });
  }

  // ---------------------------------------------------------------- form inputs

  function syncInputs() {
    var f = state.form;

    $('#portmode-auto').checked = f.portMode === 'auto';
    $('#portmode-fixed').checked = f.portMode === 'fixed';
    $('#port-manual').value = f.port;
    state.portOther = false;
    $('#baud').value = f.baud;
    $('#usb-ids').value = f.usbIds;
    $('#reconnect').value = f.reconnect;
    $('#timeout').value = f.timeout;
    $('#invert').checked = f.invert;
    $('#noise').value = f.noise;
    $('#curve').value = f.curve;
    $('#curve-range').value = f.curveRange;

    renderCurve();
    renderPorts();
  }

  function bindInputs() {
    function bindText(selector, prop, field) {
      $(selector).addEventListener('input', function () {
        state.form[prop] = this.value;
        onFormChanged(field);
      });
    }

    bindText('#baud', 'baud', 'baud_rate');
    bindText('#usb-ids', 'usbIds', 'usb_ids');
    bindText('#reconnect', 'reconnect', 'reconnect_max_interval_seconds');
    bindText('#timeout', 'timeout', 'connection_timeout_seconds');

    $('#curve').addEventListener('change', function () {
      state.form.curve = this.value;

      // a range that can't be right is hidden for the linear curve: go back to the saved one
      var typed = toNumber(state.form.curveRange, NaN);

      if (this.value !== 'log' && !(typed >= 10 && typed <= 80)) {
        state.form.curveRange = state.baseline.curveRange;
        $('#curve-range').value = state.form.curveRange;
      }

      onFormChanged('volume_curve');
      renderCurve();
    });

    $('#curve-range').addEventListener('input', function () {
      state.form.curveRange = this.value;
      onFormChanged('volume_curve_range_db');
      renderCurve();
    });

    $('#port-manual').addEventListener('input', function () {
      state.form.port = this.value;
      onFormChanged('com_port');
    });

    $('#invert').addEventListener('change', function () {
      state.form.invert = this.checked;
      onFormChanged();
    });

    $('#noise').addEventListener('change', function () {
      state.form.noise = this.value;
      onFormChanged('noise_reduction');
    });

    document.querySelectorAll('input[name="portmode"]').forEach(function (radio) {
      radio.addEventListener('change', function () {
        state.form.portMode = this.value;

        if (this.value === 'fixed' && !state.form.port.trim()) {
          var likely = state.ports.filter(function (p) { return p.likely; })[0] || state.ports[0];
          state.form.port = likely ? likely.name : '';
          state.portOther = !likely;
        }

        renderPorts();
        onFormChanged('com_port');
      });
    });

    $('#port-select').addEventListener('change', function () {
      state.portOther = this.value === '__other__';

      if (!state.portOther) {
        state.form.port = this.value;
      }

      renderPorts();
      onFormChanged('com_port');

      if (this.value === '__other__') {
        $('#port-manual').focus();
      }
    });

    $('#ports-refresh').addEventListener('click', loadPorts);

    $('#autostart').addEventListener('change', function () {
      var box = this;
      var wanted = box.checked;

      box.disabled = true;
      setText('#err-autostart', '');

      api('PUT', 'autostart', { enabled: wanted }).then(function (res) {
        state.autostart = res;
        box.checked = res.enabled;
      }, function (err) {
        box.checked = !wanted;
        setText('#err-autostart', errorText(err));
      }).then(function () {
        box.disabled = !state.autostart.supported;
      });
    });

    bindController();

    $('#add-slider').addEventListener('click', function () {
      state.manualSliders = Math.min(sliderRows() + 1, MAX_SLIDERS);
      renderSliders();

      var select = document.getElementById('sel-' + (sliderRows() - 1));
      if (select) {
        select.focus();
      }
    });

    $('#refresh-targets').addEventListener('click', function () {
      var button = this;
      button.disabled = true;

      api('POST', 'targets/refresh').then(function (res) {
        state.targets = res;
        renderSliders();
      }, function () { /* the list simply stays as it was */ }).then(function () {
        button.disabled = false;
      });
    });

    $('#save').addEventListener('click', save);
    $('#discard').addEventListener('click', discard);

    $('#cal-start').addEventListener('click', startCalibration);

    $('#cal-cancel').addEventListener('click', function () {
      api('POST', 'calibration/cancel').then(function (res) { state.cal = res; renderCalibration(); }, calibrationFailed);
    });

    $('#cal-reset').addEventListener('click', function () {
      if (!window.confirm(t('calibration.reset_confirm'))) {
        return;
      }

      setText('#err-calibration', '');
      api('POST', 'calibration/reset').then(function (res) { state.cal = res; renderCalibration(); }, calibrationFailed);
    });

    window.addEventListener('beforeunload', function (event) {
      if (isDirty()) {
        event.preventDefault();
        event.returnValue = '';
      }
    });
  }

  function calibrationFailed(err) {
    setText('#err-calibration', errorText(err));
  }

  function startCalibration() {
    setText('#err-calibration', '');
    return api('POST', 'calibration/start').then(function (res) { state.cal = res; renderCalibration(); }, calibrationFailed);
  }

  // ---------------------------------------------------------------- connection section

  function portLabel(p) {
    var text = p.name;

    if (p.usb && p.vid) {
      text += ' – USB ' + p.vid + ':' + p.pid;
    }

    return p.likely ? text + ' (' + t('conn.likely') + ')' : text;
  }

  function renderPorts() {
    if (!state.form) {
      return;
    }

    var fixed = state.form.portMode === 'fixed';
    var select = $('#port-select');

    $('#port-fixed').hidden = !fixed;

    clear(select);

    var inList = state.ports.some(function (p) { return p.name === state.form.port; });

    state.ports.forEach(function (p) {
      select.appendChild(h('option', { value: p.name }, portLabel(p)));
    });

    if (!inList && state.form.port !== '' && !state.portOther) {
      select.appendChild(h('option', { value: state.form.port }, t('conn.not_detected', { port: state.form.port })));
      inList = true;
    }

    select.appendChild(h('option', { value: '__other__' }, t('conn.other_port')));

    var other = state.portOther || !inList;

    select.value = other ? '__other__' : state.form.port;
    $('#port-manual-row').hidden = !other;

    var note = '';

    if (state.portsError) {
      note = t('conn.ports_error', { error: state.portsError });
    } else if (!state.ports.length) {
      note = t('conn.no_ports');
    }

    setText('#ports-note', note);

    var defaults = state.info ? (state.info.default_usb_ids || []).join(', ') : '';
    setText('#usb-ids-hint', t('conn.usb_ids_hint', { defaults: defaults }));
  }

  function loadPorts() {
    return api('GET', 'ports').then(function (res) {
      state.ports = res.ports || [];
      state.portsError = res.error || '';
      renderPorts();
    }, function () { /* keep the old list */ });
  }

  // ---------------------------------------------------------------- status section

  function renderConnection() {
    var c = state.conn;
    var stateKey = STATE_LABELS[c.state] || STATE_LABELS.disconnected;

    ['#top-dot', '#status-dot'].forEach(function (selector) {
      $(selector).className = 'dot ' + (c.state || 'disconnected');
    });

    setText('#top-pill-text', t(stateKey));

    var headline = t(stateKey);
    var detail = '';

    if (c.state === 'connected') {
      headline = c.port ? t('status.connected_on', { port: c.port }) : headline;
      detail = c.configured_port && c.configured_port.toLowerCase() === 'auto' ? t('status.found_automatically') : '';
    } else if (c.state === 'connecting') {
      detail = t('status.connecting_detail');
    } else {
      detail = c.error ? t('status.last_error', { error: c.error }) : t('status.disconnected_detail');
    }

    setText('#status-text', headline);
    setText('#status-detail', detail);

    renderCalibration();
    renderController();
  }

  function percentText(p) {
    return Math.round(p * 100) + '%';
  }

  function targetSummary(index) {
    var names = (state.form && state.form.mapping[index]) || [];
    return names.map(displayName).join(', ');
  }

  // builds one row per slider in the container; kind "percent" shows what deej applies, "raw" the controller values
  function buildBars(container, kind) {
    clear(container);

    for (var i = 0; i < state.detected; i++) {
      var fill = h('i');
      var value = h('span', { class: 'bar-value' }, kind === 'raw' ? '0' : '0%');
      var summary = kind === 'percent' ? targetSummary(i) : '';

      container.appendChild(h('div', { class: 'bar-row' }, [
        h('div', { class: 'bar-label', title: summary }, [
          t('sliders.slider_n', { n: i }),
          summary ? h('small', {}, summary) : null
        ]),
        h('div', {
          class: 'bar',
          role: 'meter',
          'aria-label': t('sliders.level_of', { n: i }),
          'aria-valuemin': '0',
          'aria-valuemax': kind === 'raw' ? '1023' : '100',
          'aria-valuenow': '0'
        }, [fill]),
        value
      ]));

      liveBars.push({ fill: fill, value: value, kind: kind, index: i, meter: fill.parentNode });
    }
  }

  function renderLive() {
    liveBars = [];

    buildBars($('#live'), 'percent');
    buildBars($('#cal-live'), 'raw');

    $('#live-empty').hidden = state.detected > 0;

    updateLive();
  }

  function updateLive() {
    var live = state.live;

    liveBars.forEach(function (bar) {
      var raw = live && live.raw && live.raw[bar.index] !== undefined ? live.raw[bar.index] : null;
      var percent = live && live.percent && live.percent[bar.index] !== undefined ? live.percent[bar.index] : null;

      if (bar.kind === 'raw') {
        if (raw === null) { return; }

        bar.fill.style.setProperty('--v', String(Math.max(0, Math.min(1, raw / 1023))));
        bar.value.textContent = String(raw);
        bar.meter.setAttribute('aria-valuenow', String(raw));
      } else {
        if (percent === null) { return; }

        bar.fill.style.setProperty('--v', String(Math.max(0, Math.min(1, percent))));
        bar.value.textContent = percentText(percent);
        bar.meter.setAttribute('aria-valuenow', String(Math.round(percent * 100)));
      }
    });

    Object.keys(miniBars).forEach(function (key) {
      var percent = live && live.percent ? live.percent[key] : undefined;

      if (percent !== undefined) {
        miniBars[key].style.setProperty('--v', String(Math.max(0, Math.min(1, percent))));
        miniBars[key].parentNode.setAttribute('aria-valuenow', String(Math.round(percent * 100)));
      }
    });
  }

  function onSliders(sample) {
    state.live = sample;

    var count = (sample.raw || []).length;

    if (count !== state.detected) {
      state.detected = count;
      renderSliders();
      renderLive();
      return;
    }

    updateLive();
  }

  // ---------------------------------------------------------------- volume curve

  // The gain deej applies for a slider position x between 0 and 1 (pkg/deej/volume_curve.go, ADR-0014). The page
  // only needs it for the hint under the curve setting, so the numbers match what the client really does:
  //   linear: gain = x
  //   log:    gain = (10^((x - 1) * R / 20) - 10^(-R / 20)) / (1 - 10^(-R / 20)),  R = range in dB
  // The two must stay the same. dB is 20 * log10(gain). Sounds half as loud per 10 dB less (rule of thumb).
  function curveGain(curve, rangeDB, x) {
    if (curve !== 'log') {
      return x;
    }

    var floor = Math.pow(10, -rangeDB / 20);

    return (Math.pow(10, (x - 1) * rangeDB / 20) - floor) / (1 - floor);
  }

  function dbText(gain) {
    var db = Math.round(20 * Math.log(gain) / Math.LN10);

    return (db < 0 ? '\u2212' : '') + Math.abs(db);
  }

  function renderCurve() {
    var f = state.form;

    if (!f) {
      return;
    }

    var range = toNumber(f.curveRange, NaN);
    var rangeValid = range >= 10 && range <= 80;
    var isLog = f.curve === 'log';

    // a range that can't be right stays visible even for the linear curve, so its error has a place
    var rangeError = state.fieldErrors.some(function (fe) { return fe.field === 'volume_curve_range_db'; });
    $('#curve-range-field').hidden = !isLog && !rangeError;

    // the per-slider selects tell what "use default" means now
    document.querySelectorAll('option[data-curve-default]').forEach(function (option) {
      option.textContent = t('sliders.curve_default', { curve: curveName(f.curve) });
    });

    var box = $('#curve-preview');
    var list = $('#curve-preview-list');

    clear(list);

    if ((f.curve !== 'linear' && !isLog) || (isLog && !rangeValid)) {
      box.hidden = true;
      return;
    }

    box.hidden = false;
    setText('#curve-preview-title', t('behaviour.curve_preview_title'));

    [0.25, 0.5, 0.75].forEach(function (x) {
      var gain = curveGain(f.curve, range, x);
      list.appendChild(h('li', {}, t('behaviour.curve_preview_item', { pos: Math.round(x * 100), db: dbText(gain) })));
    });

    var half = curveGain(f.curve, range, 0.5);
    var loud = Math.round(Math.pow(2, 20 * Math.log(half) / Math.LN10 / 10) * 100);

    setText('#curve-preview-note', t('behaviour.curve_preview_half', { db: dbText(half), loud: loud }));
  }

  // ---------------------------------------------------------------- sliders section

  function displayName(name) {
    var key = SPECIAL_LABELS[name.toLowerCase()];
    return key ? t(key) : name;
  }

  function sliderRows() {
    var highest = -1;

    Object.keys(state.form ? state.form.mapping : {}).forEach(function (key) {
      highest = Math.max(highest, parseInt(key, 10));
    });

    return Math.min(MAX_SLIDERS, Math.max(state.detected, highest + 1, state.manualSliders, 1));
  }

  function addTarget(index, name) {
    name = name.trim();

    if (!name) {
      return;
    }

    var list = state.form.mapping[index] || [];

    var exists = list.some(function (existing) { return existing.toLowerCase() === name.toLowerCase(); });
    if (!exists) {
      list.push(name);
      state.form.mapping[index] = list;
    }

    onFormChanged('slider_mapping.' + index);
    renderSliders();
    renderLive();
  }

  function removeTarget(index, position) {
    var list = state.form.mapping[index] || [];

    list.splice(position, 1);

    if (!list.length) {
      delete state.form.mapping[index];
    }

    onFormChanged('slider_mapping.' + index);
    renderSliders();
    renderLive();

    var input = document.getElementById('in-' + index);
    if (input) {
      input.focus({ preventScroll: true });
    }
  }

  function optionGroup(label, names) {
    if (!names.length) {
      return null;
    }

    return h('optgroup', { label: label }, names.map(function (name) {
      var shown = displayName(name);
      return h('option', { value: name }, shown === name ? name : shown + ' (' + name + ')');
    }));
  }

  function curveName(curve) {
    return t(curve === 'log' ? 'sliders.curve_log' : 'sliders.curve_linear');
  }

  function sliderCard(index) {
    var targets = state.form.mapping[index] || [];

    var chips = targets.map(function (name, position) {
      var shown = displayName(name);

      return h('li', { class: 'chip' }, [
        h('span', {}, [shown, shown !== name ? h('small', {}, ' ' + name) : null]),
        h('button', {
          type: 'button',
          'aria-label': t('sliders.remove_target', { target: shown, n: index }),
          title: t('sliders.remove'),
          onclick: function () { removeTarget(index, position); }
        }, '×')
      ]);
    });

    if (!chips.length) {
      chips.push(h('li', { class: 'empty-chip' }, t('sliders.no_targets')));
    }

    var select = h('select', { id: 'sel-' + index, 'aria-label': t('sliders.pick_label', { n: index }) }, [
      h('option', { value: '' }, t('sliders.pick_placeholder')),
      optionGroup(t('sliders.group_special'), state.targets.special || []),
      optionGroup(t('sliders.group_apps'), state.targets.processes || []),
      optionGroup(t('sliders.group_devices'), state.targets.devices || [])
    ]);

    select.addEventListener('change', function () {
      if (this.value) {
        addTarget(index, this.value);
      }
    });

    var input = h('input', {
      type: 'text',
      id: 'in-' + index,
      autocomplete: 'off',
      spellcheck: 'false',
      'aria-label': t('sliders.type_label', { n: index }),
      placeholder: t('sliders.type_placeholder')
    });

    function addTyped() {
      if (input.value.trim()) {
        addTarget(index, input.value);
      }
    }

    input.addEventListener('keydown', function (event) {
      if (event.key === 'Enter') {
        event.preventDefault();
        addTyped();
      }
    });

    var fill = h('i');
    miniBars[index] = fill;

    var curveSelect = h('select', { id: 'curve-' + index, 'aria-label': t('sliders.curve_label', { n: index }) }, [
      h('option', { value: '', 'data-curve-default': '1' }, t('sliders.curve_default', { curve: curveName(state.form.curve) })),
      h('option', { value: 'linear' }, t('sliders.curve_linear')),
      h('option', { value: 'log' }, t('sliders.curve_log'))
    ]);

    curveSelect.value = state.form.sliderCurves[index] || '';

    curveSelect.addEventListener('change', function () {
      if (this.value) {
        state.form.sliderCurves[index] = this.value;
      } else {
        delete state.form.sliderCurves[index];
      }

      onFormChanged('slider_curves.' + index);
    });

    return h('article', { class: 'slider', 'aria-labelledby': 'sl-h-' + index }, [
      h('div', { class: 'slider-head' }, [
        h('h3', { id: 'sl-h-' + index }, t('sliders.slider_n', { n: index })),
        h('div', {
          class: 'bar',
          role: 'meter',
          'aria-label': t('sliders.level_of', { n: index }),
          'aria-valuemin': '0',
          'aria-valuemax': '100',
          'aria-valuenow': '0'
        }, [fill])
      ]),
      h('ul', { class: 'chips', 'aria-label': t('sliders.targets_of', { n: index }) }, chips),
      h('div', { class: 'add-row' }, [
        select,
        input,
        h('button', { type: 'button', class: 'btn', onclick: addTyped }, t('sliders.add_target'))
      ]),
      h('p', { class: 'field-error', id: 'err-slider-' + index, role: 'alert' }),
      h('div', { class: 'curve-row' }, [
        h('label', { for: 'curve-' + index }, t('sliders.curve')),
        curveSelect,
        h('span', { class: 'field-error', id: 'err-curve-' + index, role: 'alert' })
      ])
    ]);
  }

  function renderSliders() {
    if (!state.form) {
      return;
    }

    var active = document.activeElement;
    var focusId = active && active.id && $('#slider-list').contains(active) ? active.id : '';

    var list = $('#slider-list');

    // rebuilding empties the list for a moment. Without these two lines the page gets shorter, the browser
    // moves the scroll position up, and the page jumps (and, with smooth scrolling, travels) back afterwards
    var scrollY = window.pageYOffset;
    list.style.minHeight = list.offsetHeight + 'px';

    clear(list);
    miniBars = {};

    var rows = sliderRows();

    for (var i = 0; i < rows; i++) {
      list.appendChild(sliderCard(i));
    }

    $('#add-slider').disabled = rows >= MAX_SLIDERS;

    list.style.minHeight = '';
    window.scrollTo({ top: scrollY, left: window.pageXOffset, behavior: 'instant' });

    if (focusId) {
      var again = document.getElementById(focusId);
      if (again) {
        again.focus({ preventScroll: true });
      }
    }

    applyFieldErrors();
    updateLive();
  }

  // ---------------------------------------------------------------- controller section

  function controllerLimits() {
    var c = state.controller;

    return {
      max: c.supported && c.max_sliders > 0 ? Math.min(c.max_sliders, MAX_CONTROLLER_SLIDERS) : MAX_CONTROLLER_SLIDERS,
      allowed: c.supported && c.allowed_pins.length ? c.allowed_pins : null
    };
  }

  // the first pins that no slider uses yet, to give new sliders a pin
  function unusedPin(used) {
    var limits = controllerLimits();
    var pin = 0;

    if (limits.allowed) {
      var free = limits.allowed.filter(function (p) { return used.indexOf(p) < 0; });
      return free.length ? free[0] : limits.allowed[0];
    }

    while (used.indexOf(pin) >= 0) {
      pin++;
    }

    return pin;
  }

  function setPinCount(count) {
    var limits = controllerLimits();
    var pins = state.form.pins;

    count = Math.max(1, Math.min(limits.max, count));

    while (pins.length > count) {
      pins.pop();
    }

    while (pins.length < count) {
      pins.push(unusedPin(pins));
    }
  }

  function pinSelect(index, pin, limits) {
    var options = (limits.allowed || []).slice();

    // a pin from config.yaml that the controller does not offer stays visible, so it can be seen and changed
    if (options.indexOf(pin) < 0) {
      options.push(pin);
    }

    if (!limits.allowed) {
      for (var p = 0; p <= 10; p++) {
        if (options.indexOf(p) < 0) {
          options.push(p);
        }
      }
    }

    options.sort(function (a, b) { return a - b; });

    var select = h('select', { id: 'ctl-pin-' + index }, options.map(function (option) {
      var offered = !limits.allowed || limits.allowed.indexOf(option) >= 0;
      var label = offered ? t('controller.pin_option', { pin: option }) : t('controller.pin_unavailable', { pin: option });

      return h('option', { value: String(option) }, label);
    }));

    select.value = String(pin);

    select.addEventListener('change', function () {
      state.form.pins[index] = parseInt(this.value, 10);
      onFormChanged(PINS_FIELD);
      renderController();

      var again = document.getElementById('ctl-pin-' + index);
      if (again) {
        again.focus({ preventScroll: true });
      }
    });

    return select;
  }

  function renderPinRows() {
    var limits = controllerLimits();
    var pins = state.form.pins;
    var grid = $('#ctl-pins');

    // rebuilding closes an open drop-down: only do it when something shown has changed
    var signature = JSON.stringify([pins, limits, state.fieldErrors.map(function (fe) { return fe.field; })]);

    if (grid.firstChild && grid.getAttribute('data-sig') === signature) {
      return;
    }

    grid.setAttribute('data-sig', signature);
    clear(grid);

    pins.forEach(function (pin, index) {
      var duplicate = pins.some(function (other, j) { return j !== index && other === pin; });

      // the server says the same once the page was saved, then its text is the one to show
      var reported = state.fieldErrors.some(function (fe) { return fe.field === PINS_FIELD + '.' + index; });
      var select = pinSelect(index, pin, limits);

      if (duplicate) {
        select.setAttribute('aria-invalid', 'true');
        select.setAttribute('aria-describedby', 'dup-ctl-pin-' + index);
      }

      grid.appendChild(h('div', { class: 'pin-row' }, [
        h('label', { for: 'ctl-pin-' + index }, t('controller.pin_label', { n: index })),
        select,
        h('span', { class: 'pin-dup', id: 'dup-ctl-pin-' + index }, duplicate && !reported ? t('errors.controller_pin_duplicate', { pin: pin, n: index }) : ''),
        h('span', { class: 'field-error', id: 'err-ctl-pin-' + index, role: 'alert' })
      ]));
    });
  }

  function renderController() {
    if (!state.form) {
      return;
    }

    var c = state.controller;
    var connected = state.conn.state === 'connected';
    var limits = controllerLimits();
    var pins = state.form.pins;
    var custom = pins.length > 0;
    var shown = CONTROLLER_STATES[c.state];

    var text;
    var dot = '';

    if (!connected) {
      text = c.supported && c.firmware ? t('controller.state_offline_known', { version: c.firmware }) : t('controller.state_offline');
    } else if (shown) {
      text = t(shown.text, { version: c.firmware || '' });
      dot = shown.dot;
    } else {
      text = t('controller.state_waiting');
    }

    $('#ctl-dot').className = 'dot' + (dot && connected ? ' ' + dot : '');
    setText('#ctl-state', text);

    // explanations
    var note = '';

    if (connected && c.state === 'legacy') {
      note = t('controller.note_legacy');
    } else if (!connected && !c.supported) {
      note = t('controller.note_offline');
    }

    if (connected && c.state === 'error' && CONTROLLER_ERRORS[c.error]) {
      note = t(CONTROLLER_ERRORS[c.error]);
    }

    if (custom && !c.supported && connected && c.state === 'legacy') {
      note += ' ' + t('controller.note_config_pins', { pins: pins.join(', ') });
    }

    setText('#ctl-note', note.trim());

    // the editor needs to know what the controller offers
    var editable = c.supported;

    $('#ctl-defaults-box').hidden = !(editable && !custom);
    $('#ctl-editor').hidden = !(editable && custom);
    $('#ctl-reset-row').hidden = !custom;

    if (editable && !custom) {
      setText('#ctl-defaults-text', t('controller.defaults_active'));
    }

    if (editable && custom) {
      $('#ctl-count').max = String(limits.max);

      if (document.activeElement !== $('#ctl-count')) {
        $('#ctl-count').value = String(pins.length);
      }

      setText('#ctl-count-hint', t('controller.count_hint', { max: limits.max }));
      setText('#ctl-pins-hint', limits.allowed ? t('controller.pins_hint', { pins: limits.allowed.join(', ') }) : '');

      renderPinRows();
    }

    var baselinePins = state.baseline ? state.baseline.pins : [];
    $('#ctl-changed-hint').hidden = !(editable && !sameList(pins, baselinePins));

    $('#ctl-cal-hint').hidden = !state.calibrationHint;
    $('#ctl-cal-start').disabled = !connected || c.state === 'applying' || !!state.cal.running;

    if (state.fieldErrors.length) {
      applyFieldErrors();
    }
  }

  function bindController() {
    $('#ctl-customize').addEventListener('click', function () {
      var limits = controllerLimits();
      var count = state.detected > 0 ? state.detected : Math.min(5, limits.max);

      state.form.pins = [];
      setPinCount(count);

      onFormChanged(PINS_FIELD);
      renderController();

      var first = document.getElementById('ctl-pin-0');
      if (first) {
        first.focus();
      }
    });

    $('#ctl-reset').addEventListener('click', function () {
      state.form.pins = [];
      onFormChanged(PINS_FIELD);
      renderController();
    });

    $('#ctl-count').addEventListener('input', function () {
      var wanted = toInt(this.value, 0);

      if (wanted >= 1 && wanted <= controllerLimits().max) {
        setPinCount(wanted);
        onFormChanged(PINS_FIELD);
        renderController();
      }
    });

    $('#ctl-count').addEventListener('change', function () {
      this.value = String(state.form.pins.length);
    });

    $('#ctl-cal-start').addEventListener('click', function () {
      document.getElementById('calibration').scrollIntoView();
      startCalibration();
    });

    $('#ctl-cal-later').addEventListener('click', function () {
      state.calibrationHint = false;
      renderController();
    });
  }

  // ---------------------------------------------------------------- calibration section

  function renderCalibration() {
    var cal = state.cal;
    var connected = state.conn.state === 'connected';
    var calibrated = cal.calibrated || [];

    $('#calibration').hidden = cal.available === false;

    setText('#cal-summary', calibrated.length
      ? t('calibration.summary_some', { count: calibrated.length, sliders: calibrated.join(', ') })
      : t('calibration.summary_none'));

    $('#cal-start').hidden = !!cal.running;
    $('#cal-start').disabled = !connected;
    $('#cal-cancel').hidden = !cal.running;
    $('#cal-reset').disabled = !!cal.running || !calibrated.length;

    setText('#cal-hint', !connected && !cal.running ? t('calibration.needs_connection') : '');

    $('#cal-wizard').hidden = !cal.running;

    if (cal.running) {
      var promptKey = WIZARD_PROMPTS[cal.status] || WIZARD_PROMPTS.starting;

      setText('#cal-prompt', t(promptKey));
      setText('#cal-step', cal.step ? t('calibration.step', { step: cal.step, steps: cal.steps }) : '');

      var progress = $('#cal-progress');
      progress.setAttribute('aria-valuenow', String(cal.step || 0));
      progress.setAttribute('aria-valuemax', String(cal.steps || 3));
      progress.firstChild.style.setProperty('--v', String((cal.step || 0) / (cal.steps || 3)));
    }

    var result = $('#cal-result');
    result.className = 'result';
    result.textContent = '';

    if (!cal.running && cal.last_result) {
      var code = cal.last_result.code;
      var key = { saved: 'calibration.result_saved', cancelled: 'calibration.result_cancelled', failed: 'calibration.result_failed' }[code];

      if (code === 'saved' && state.calibrationHint) {
        state.calibrationHint = false;
        renderController();
      }

      if (key) {
        result.textContent = t(key, { detail: cal.last_result.detail || '' });
        result.className = 'result ' + (code === 'saved' ? 'ok' : (code === 'failed' ? 'bad' : ''));
      }
    }
  }

  // ---------------------------------------------------------------- live connection to deej

  function connectEvents() {
    events = new EventSource('api/events?token=' + encodeURIComponent(token));

    function on(name, handler) {
      events.addEventListener(name, function (event) {
        try {
          handler(JSON.parse(event.data));
        } catch (e) { /* ignore a malformed event */ }
      });
    }

    on('connection', function (data) { state.conn = data; renderConnection(); });
    on('calibration', function (data) { state.cal = data; renderCalibration(); });
    on('controller', function (data) { state.controller = data; renderController(); });
    on('sliders', onSliders);
    on('config', function (data) {
      if (state.revision !== null && data.revision !== state.revision) {
        checkExternal(false);
      }
    });

    events.onopen = function () {
      removeBanner('offline');
    };

    events.onerror = function () {
      scheduleServerCheck();
    };
  }

  // the stream broke: either a hiccup (the browser reconnects by itself) or deej closed the server
  function scheduleServerCheck() {
    if (checkTimer || state.serverGone) {
      return;
    }

    checkTimer = setTimeout(function () {
      checkTimer = null;

      api('POST', 'ping').then(function () {
        removeBanner('offline');
      }, function () {
        serverGone();
      });
    }, 3000);
  }

  function serverGone() {
    state.serverGone = true;

    if (events) {
      events.close();
    }

    banner('gone', 'error', t('banner.server_gone'), []);
    updateSaveBar();
  }

  function keepAlive() {
    setInterval(function () {
      if (document.visibilityState === 'visible' && !state.serverGone) {
        api('POST', 'ping').then(null, scheduleServerCheck);
      }
    }, PING_INTERVAL_MS);

    document.addEventListener('visibilitychange', function () {
      if (document.visibilityState === 'visible' && !state.serverGone) {
        api('POST', 'ping').then(null, scheduleServerCheck);
      }
    });
  }

  // ---------------------------------------------------------------- start

  function findToken() {
    var found = new URLSearchParams(window.location.search).get('token');

    try {
      if (found) {
        sessionStorage.setItem('deej-token', found);

        // keep the token out of the address bar and the history, but only if a reload can still find it
        if (sessionStorage.getItem('deej-token') === found) {
          window.history.replaceState(null, '', window.location.pathname);
        }
      } else {
        found = sessionStorage.getItem('deej-token');
      }
    } catch (e) { /* storage blocked: the token stays in the address bar */ }

    return found || '';
  }

  function loadAll() {
    var jobs = [
      api('GET', 'info').then(function (info) { state.info = info; }),
      api('GET', 'targets').then(function (targets) { state.targets = targets; }),
      loadPorts(),
      api('GET', 'connection').then(function (conn) { state.conn = conn; }),
      api('GET', 'autostart').then(function (a) { state.autostart = a; }),
      api('GET', 'calibration').then(function (cal) { state.cal = cal; }),
      api('GET', 'controller').then(function (controller) { state.controller = controller; })
    ].map(function (job) { return job.then(null, function () { /* a missing piece is not fatal */ }); });

    var settings = api('GET', 'settings').then(function (res) {
      state.revision = res.revision;
      state.baseline = settingsToForm(res.settings);
      state.form = clone(state.baseline);
    });

    return Promise.all(jobs).then(function () { return settings; });
  }

  function start() {
    i18n.apply();
    document.title = t('app.title');

    token = findToken();

    if (!token) {
      banner('token', 'error', t('banner.no_token'), []);
      return;
    }

    bindInputs();
    keepAlive();

    loadAll().then(function () {
      $('#advanced').open = state.form.usbIds !== '';

      var box = $('#autostart');
      box.checked = !!state.autostart.enabled;
      box.disabled = !state.autostart.supported;

      if (!state.autostart.supported) {
        setText('#err-autostart', t('behaviour.autostart_unavailable'));
      }

      syncInputs();
      renderSliders();
      renderLive();
      renderConnection();
      updateSaveBar();
    }, function (err) {
      if (err.code === 'bad_token') {
        banner('token', 'error', t('banner.no_token'), []);
      } else if (err.code === 'network') {
        serverGone();
      } else {
        banner('config-error', 'error', errorText(err));
      }

      // show what we have; the rest of the page stays usable for the connection and calibration
      state.form = state.form || settingsToForm({
        slider_mapping: {}, invert_sliders: false, com_port: 'auto', baud_rate: 9600, noise_reduction: 'default',
        usb_ids: [], reconnect_max_interval_seconds: 10, connection_timeout_seconds: 5, controller: { pins: [] }
      });
      state.baseline = state.baseline || clone(state.form);

      syncInputs();
      renderSliders();
      renderLive();
      renderConnection();
    }).then(connectEvents);
  }

  i18n.load().then(start, function () {
    document.body.appendChild(document.createTextNode('Could not load the language files.'));
  });
})();
