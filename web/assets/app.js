/* Heat-number material traceability ledger — the local interface.
 *
 * Every rule lives in the Go package behind /api: what may be released, what
 * may be issued to which job, what may ship. This file draws the answers and
 * shows the ledger's own reason when an edit is refused.
 *
 * Everything is built with createElement and textContent, never innerHTML: a
 * heat number or a note is whatever someone typed. */
(function () {
  "use strict";

  var state = null;
  var reviewing = 0;

  /* ---------- helpers ---------- */

  function byId(id) { return document.getElementById(id); }
  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = String(text);
    return n;
  }
  function clear(n) { while (n.firstChild) n.removeChild(n.firstChild); }
  function td(row, text, cls) { var c = el("td", cls, text); row.appendChild(c); return c; }
  function flash(msg, level) {
    var box = byId("flash");
    box.textContent = msg || "";
    if (level) box.setAttribute("data-level", level); else box.removeAttribute("data-level");
    box.hidden = !msg;
  }
  function api(method, path, body, raw, headers) {
    var opts = { method: method, headers: headers || {} };
    if (method !== "GET") opts.headers["X-Ledger"] = "1";
    if (raw !== undefined) opts.body = raw;
    else if (body !== undefined) { opts.headers["Content-Type"] = "application/json"; opts.body = JSON.stringify(body); }
    return fetch(path, opts).then(function (res) {
      return res.json().then(function (data) {
        if (!res.ok) throw new Error((data && data.error) || ("the ledger returned " + res.status));
        return data;
      });
    });
  }
  function fail(err) { flash(err.message || String(err), "bad"); window.scrollTo({ top: 0, behavior: "smooth" }); }
  function heat(id) { return state.heats.find(function (h) { return h.id === id; }); }
  function job(id) { return state.jobs.find(function (j) { return j.id === id; }); }
  function heatName(h) { return h ? h.heatNo + (h.lotNo ? " / " + h.lotNo : "") + " (" + h.mill + ")" : "?"; }
  function formData(form) {
    var out = {};
    Array.prototype.forEach.call(form.elements, function (f) {
      if (!f.name) return;
      if (f.type === "checkbox") out[f.name] = f.checked;
      else out[f.name] = f.value;
    });
    return out;
  }
  function fill(form, obj) {
    Array.prototype.forEach.call(form.elements, function (f) {
      if (!f.name || !(f.name in obj)) return;
      if (f.type === "checkbox") f.checked = !!obj[f.name];
      else f.value = obj[f.name] === null || obj[f.name] === undefined ? "" : obj[f.name];
    });
  }
  function options(select, items, keep) {
    var prev = select.value;
    clear(select);
    items.forEach(function (it) {
      var o = el("option", null, it[1]);
      o.value = it[0];
      select.appendChild(o);
    });
    if (keep && items.some(function (it) { return String(it[0]) === prev; })) select.value = prev;
  }
  function button(text, cls, fn) {
    var b = el("button", "link" + (cls ? " " + cls : ""), text);
    b.type = "button";
    b.addEventListener("click", fn);
    return b;
  }
  function link(text, href, download) {
    var a = el("a", "link", text);
    a.href = href;
    if (download) a.setAttribute("download", "");
    else { a.target = "_blank"; a.rel = "noopener"; }
    return a;
  }
  function chip(status) { return el("span", "chip " + status, status); }

  /* ---------- load and draw ---------- */

  function load() {
    return api("GET", "/api/state").then(function (s) {
      state = s;
      draw();
    }).catch(fail);
  }

  function draw() {
    byId("data-file").textContent = state.dataFile;
    byId("where").textContent = "Ledger: " + state.dataFile + " · Mill certificates: " + state.certDir + ". Back up both together.";
    var certOpts = [["", "none / not stated"]].concat(state.certTypes.map(function (c) { return [c.code, c.label]; }));
    options(byId("h-certType"), certOpts, true);
    options(byId("j-minCert"), [["", "no requirement"]].concat(state.certTypes.map(function (c) { return [c.code, c.label]; })), true);
    drawHeats();
    drawJobs();
    drawFloor();
    drawShipments();
    drawTraceSelect();
    drawSettings();
    if (reviewing) openReview(reviewing);
  }

  function drawHeats() {
    var body = byId("heat-table").tBodies[0];
    clear(body);
    byId("heat-empty").hidden = state.heats.length > 0;
    state.heats.slice().reverse().forEach(function (h) {
      var tr = el("tr");
      td(tr).appendChild(chip(h.status));
      var c = td(tr, h.heatNo);
      if (h.lotNo) c.appendChild(el("div", "muted", "lot " + h.lotNo));
      c.appendChild(el("div", "muted", "received " + h.receivedOn));
      c = td(tr, h.grade);
      if (h.form || h.size) c.appendChild(el("div", "muted", [h.form, h.size].filter(Boolean).join(" ")));
      td(tr, h.mill);
      c = td(tr, h.certNo ? h.certNo + (h.certType ? " · " + h.certType : "") : "—");
      if (h.cert) c.appendChild(el("div")).appendChild(link(h.cert.name, "/api/certs/" + h.cert.sha256));
      else if (h.certRef) c.appendChild(el("div", "muted", "paper: " + h.certRef));
      else c.appendChild(el("div", "muted", "no certificate on file"));
      td(tr, h.balance.onHand + " " + h.unit, "num");
      td(tr, h.balance.partsMade + " / " + h.balance.partsShipped, "num");
      var acts = td(tr, null, "acts");
      acts.appendChild(button("Review", null, function () { openReview(h.id); }));
      acts.appendChild(button("Edit", null, function () { editHeat(h); }));
      acts.appendChild(button("Trace", null, function () { showTrace(h.id); }));
      acts.appendChild(button("Delete", "danger", function () {
        if (!confirm("Delete heat " + heatName(h) + "? Only possible if nothing has moved.")) return;
        api("DELETE", "/api/heats/" + h.id).then(function () { flash("Heat deleted.", "ok"); load(); }).catch(fail);
      }));
      body.appendChild(tr);
    });
  }

  function editHeat(h) {
    var form = byId("heat-form");
    fill(form, h);
    byId("heat-form-title").textContent = "Edit heat " + heatName(h);
    form.scrollIntoView({ behavior: "smooth" });
  }

  function openReview(id) {
    var h = heat(id);
    if (!h) { closeReview(); return; }
    reviewing = id;
    byId("review").hidden = false;
    byId("review-title").textContent = "Incoming review — heat " + heatName(h) + " (" + h.status + ")";
    var cert = byId("review-cert");
    clear(cert);
    cert.appendChild(document.createTextNode((h.certNo || "no certificate number") + " · " + (h.certType ? "EN 10204 " + h.certType : "no EN 10204 type") + " · "));
    if (h.cert) cert.appendChild(link(h.cert.name, "/api/certs/" + h.cert.sha256));
    else cert.appendChild(document.createTextNode(h.certRef ? "paper: " + h.certRef : "no file attached"));
    byId("chk-mark").checked = h.checks.heatMarked;
    byId("chk-grade").checked = h.checks.gradeMatchesOrder;
    byId("chk-results").checked = h.checks.resultsReviewed;
    byId("review-note").value = h.statusNote || "";
  }
  function closeReview() { reviewing = 0; byId("review").hidden = true; }

  function drawJobs() {
    var body = byId("job-table").tBodies[0];
    clear(body);
    byId("job-empty").hidden = state.jobs.length > 0;
    state.jobs.slice().reverse().forEach(function (j) {
      var tr = el("tr");
      var c = td(tr, j.jobNo);
      if (j.closed) c.appendChild(el("div", "muted", "closed"));
      c = td(tr, j.customer);
      if (j.customerPo) c.appendChild(el("div", "muted", "PO " + j.customerPo));
      td(tr, j.partNo + (j.partRev ? " rev " + j.partRev : ""));
      td(tr, j.grade || "any");
      td(tr, j.minCert || "—");
      c = td(tr);
      if (!j.usage.length) c.textContent = "—";
      j.usage.forEach(function (u) {
        var h = heat(u.heatId);
        c.appendChild(el("div", "muted", (h ? h.heatNo : "?") + ": " + u.netIssued + " " + (h ? h.unit : "") + " net, " + u.made + " made, " + u.shipped + " shipped"));
      });
      var acts = td(tr, null, "acts");
      acts.appendChild(button("Edit", null, function () {
        fill(byId("job-form"), j);
        byId("job-form-title").textContent = "Edit job " + j.jobNo;
        byId("job-form").scrollIntoView({ behavior: "smooth" });
      }));
      acts.appendChild(button("Delete", "danger", function () {
        if (!confirm("Delete job " + j.jobNo + "?")) return;
        api("DELETE", "/api/jobs/" + j.id).then(function () { flash("Job deleted.", "ok"); load(); }).catch(fail);
      }));
      body.appendChild(tr);
    });
  }

  function drawFloor() {
    var kind = byId("m-kind").value;
    var jobs = state.jobs.filter(function (j) { return kind !== "issue" || !j.closed; });
    var jobOpts = jobs.map(function (j) { return [j.id, j.jobNo + " — " + j.customer + " — " + j.partNo]; });
    if (kind === "scrap") jobOpts.unshift([0, "(not against a job)"]);
    options(byId("m-job"), jobOpts, true);
    drawMoveHeats();

    var body = byId("move-table").tBodies[0];
    clear(body);
    byId("move-empty").hidden = state.movements.length > 0;
    state.movements.slice().reverse().forEach(function (m) {
      var h = heat(m.heatId), j = job(m.jobId);
      var tr = el("tr");
      td(tr, m.on);
      td(tr, m.kind);
      td(tr, h ? h.heatNo : "?");
      td(tr, j ? j.jobNo : "—");
      td(tr, m.kind === "made" ? "" : m.qty + " " + (h ? h.unit : ""), "num");
      td(tr, m.kind === "made" ? m.parts : "", "num");
      td(tr, m.note);
      td(tr, null, "acts").appendChild(button("Delete", "danger", function () {
        if (!confirm("Delete this " + m.kind + " entry? The ledger refuses if anything depends on it.")) return;
        api("DELETE", "/api/movements/" + m.id).then(function () { flash("Entry deleted.", "ok"); load(); }).catch(fail);
      }));
      body.appendChild(tr);
    });
  }

  // The heat list follows the entry: issue offers released heats, made and
  // return offer the heats the chosen job has drawn, scrap offers any heat.
  function drawMoveHeats() {
    var kind = byId("m-kind").value;
    var j = job(Number(byId("m-job").value));
    var heats = state.heats;
    if (kind === "issue") heats = heats.filter(function (h) { return h.status === "released"; });
    if ((kind === "made" || kind === "return") && j) {
      var used = j.usage.map(function (u) { return u.heatId; });
      heats = heats.filter(function (h) { return used.indexOf(h.id) >= 0; });
    }
    options(byId("m-heat"), heats.map(function (h) {
      return [h.id, heatName(h) + " — " + h.grade + " — " + h.balance.onHand + " " + h.unit + " on hand"];
    }), true);
    var h = heat(Number(byId("m-heat").value));
    byId("m-unit").textContent = h ? "in " + h.unit : "";
    byId("m-qty-field").hidden = kind === "made";
    byId("m-parts-field").hidden = kind !== "made";
  }

  function drawShipments() {
    var open = state.jobs.filter(function (j) { return j.usage.some(function (u) { return u.made > u.shipped; }); });
    options(byId("s-job"), open.map(function (j) { return [j.id, j.jobNo + " — " + j.customer + " — " + j.partNo]; }), true);
    drawShipLines();

    var body = byId("ship-table").tBodies[0];
    clear(body);
    byId("ship-empty").hidden = state.shipments.length > 0;
    state.shipments.slice().reverse().forEach(function (s) {
      var j = job(s.jobId) || {};
      var tr = el("tr");
      td(tr, s.shippedOn);
      var c = td(tr, s.shipNo);
      if (s.docRef) c.appendChild(el("div", "muted", s.docRef));
      td(tr, j.customer);
      td(tr, (j.jobNo || "") + " · " + (j.partNo || ""));
      td(tr, s.lines.reduce(function (n, l) { return n + l.parts; }, 0), "num");
      c = td(tr);
      s.lines.forEach(function (l) { var h = heat(l.heatId); c.appendChild(el("div", "muted", (h ? h.heatNo : "?") + " × " + l.parts)); });
      c = td(tr, null, "acts");
      c.appendChild(link("View", "/api/shipments/" + s.id + "/certificate.html"));
      c.appendChild(link("Pack (zip)", "/api/shipments/" + s.id + "/pack.zip", true));
      c.appendChild(link("CSV", "/api/shipments/" + s.id + "/certificate.csv", true));
      td(tr, null, "acts").appendChild(button("Delete", "danger", function () {
        if (!confirm("Delete shipment " + s.shipNo + "? Its parts become unshipped again.")) return;
        api("DELETE", "/api/shipments/" + s.id).then(function () { flash("Shipment deleted.", "ok"); load(); }).catch(fail);
      }));
      body.appendChild(tr);
    });
  }

  function drawShipLines() {
    var box = byId("s-lines");
    clear(box);
    var j = job(Number(byId("s-job").value));
    if (!j) { box.appendChild(el("p", "small", "No job has unshipped parts yet. Count parts made under 'Issue & make' first.")); return; }
    var avail = j.usage.filter(function (u) { return u.made > u.shipped; });
    box.appendChild(el("p", "small", "Or choose the heats yourself (overrides the total above):"));
    var grid = el("div", "row3");
    avail.forEach(function (u) {
      var h = heat(u.heatId);
      var f = el("div", "field");
      var lab = el("label", null, (h ? h.heatNo : "?") + " ");
      lab.appendChild(el("span", "hint", (u.made - u.shipped) + " unshipped"));
      var inp = el("input");
      inp.type = "number"; inp.min = "0"; inp.max = String(u.made - u.shipped); inp.step = "1";
      inp.setAttribute("data-heat", u.heatId);
      lab.htmlFor = inp.id = "s-line-" + u.heatId;
      f.appendChild(lab); f.appendChild(inp); grid.appendChild(f);
    });
    box.appendChild(grid);
  }

  function drawTraceSelect() {
    var found = state.heats.filter(function (h) {
      var q = byId("t-find").value.trim().toUpperCase();
      return !q || h.heatNo.toUpperCase().indexOf(q) >= 0 || (h.lotNo || "").toUpperCase().indexOf(q) >= 0;
    });
    options(byId("t-heat"), found.map(function (h) { return [h.id, heatName(h) + " — " + h.status]; }), true);
  }

  function showTrace(id) {
    selectTab("trace");
    byId("t-find").value = "";
    drawTraceSelect();
    byId("t-heat").value = String(id);
    runTrace();
  }

  function runTrace() {
    var out = byId("trace-out");
    clear(out);
    var id = Number(byId("t-heat").value);
    if (!id) { out.appendChild(el("p", "empty", "No heat matches.")); return; }
    api("GET", "/api/heats/" + id + "/trace").then(function (t) {
      var box = el("div", "tracebox");
      var head = el("div", "result-primary");
      head.appendChild(el("div", "k", "Heat " + heatName(t.heat) + " · " + t.heat.grade + " · " + t.heat.status));
      head.appendChild(el("div", "v", t.customers.length + (t.customers.length === 1 ? " customer" : " customers")));
      head.appendChild(el("div", "sub", t.summary));
      box.appendChild(head);

      box.appendChild(el("h3", null, "Customers reached"));
      box.appendChild(el("p", null, t.customers.length ? t.customers.join(", ") : "None — nothing from this heat has shipped."));

      box.appendChild(el("h3", null, "Jobs"));
      var jt = el("table", "breakdown");
      var hr = el("tr");
      ["Job", "Customer", "Part", "Material net", "Made", "Shipped", "Still in the shop"].forEach(function (x) { hr.appendChild(el("th", null, x)); });
      jt.appendChild(el("thead")).appendChild(hr);
      var jb = el("tbody");
      t.jobs.forEach(function (r) {
        var tr = el("tr");
        td(tr, r.job.jobNo); td(tr, r.job.customer); td(tr, r.job.partNo);
        td(tr, r.usage.netIssued + " " + t.heat.unit, "num"); td(tr, r.usage.made, "num"); td(tr, r.usage.shipped, "num");
        td(tr, r.usage.made - r.usage.shipped, "num");
        jb.appendChild(tr);
      });
      jt.appendChild(jb);
      box.appendChild(t.jobs.length ? jt : el("p", "empty", "Not issued to any job."));

      box.appendChild(el("h3", null, "Shipments"));
      var st = el("table", "breakdown");
      hr = el("tr");
      ["Shipped", "Shipment", "Document", "Customer", "Job", "Part", "Parts from this heat", ""].forEach(function (x) { hr.appendChild(el("th", null, x)); });
      st.appendChild(el("thead")).appendChild(hr);
      var sb = el("tbody");
      t.shipments.forEach(function (s) {
        var tr = el("tr");
        td(tr, s.shippedOn); td(tr, s.shipNo); td(tr, s.docRef); td(tr, s.customer); td(tr, s.jobNo); td(tr, s.partNo);
        td(tr, s.parts, "num");
        td(tr, null, "acts").appendChild(link("Certificate", "/api/shipments/" + s.shipmentId + "/certificate.html"));
        sb.appendChild(tr);
      });
      st.appendChild(sb);
      box.appendChild(t.shipments.length ? st : el("p", "empty", "Not shipped."));
      if (t.heat.status === "released") {
        box.appendChild(el("p", "note", "If this heat is suspect, open Review on the heat register and put it on hold: it stops further issue at once, and every certificate for the shipments above will flag it."));
      }
      out.appendChild(box);
    }).catch(fail);
  }

  function drawSettings() {
    fill(byId("settings-form"), state.settings);
    var body = byId("ret-table").tBodies[0];
    clear(body);
    state.retention.slice().reverse().forEach(function (r) {
      var tr = el("tr");
      td(tr, heatName(r.heat));
      td(tr, (r.heat.certNo || "—") + (r.heat.certType ? " · " + r.heat.certType : ""));
      var c = td(tr);
      if (r.heat.cert) c.appendChild(link(r.heat.cert.name, "/api/certs/" + r.heat.cert.sha256));
      else c.textContent = r.heat.certRef ? "paper: " + r.heat.certRef : "none";
      td(tr, r.shipments, "num");
      td(tr, r.lastShipped || "never");
      td(tr, r.retainUntil);
      body.appendChild(tr);
    });
  }

  /* ---------- tabs ---------- */

  function selectTab(name) {
    document.querySelectorAll("[data-tab]").forEach(function (b) {
      var on = b.getAttribute("data-tab") === name;
      b.setAttribute("aria-pressed", on ? "true" : "false");
      byId("panel-" + b.getAttribute("data-tab")).hidden = !on;
    });
  }

  /* ---------- wiring ---------- */

  document.querySelectorAll("[data-tab]").forEach(function (b) {
    b.addEventListener("click", function () { flash(""); selectTab(b.getAttribute("data-tab")); });
  });

  byId("heat-form").addEventListener("submit", function (e) {
    e.preventDefault();
    var d = formData(e.target);
    d.id = Number(d.id) || 0;
    var editing = d.id !== 0;
    api("POST", "/api/heats", d).then(function (h) {
      flash(editing ? "Heat " + heatName(h) + " saved." : "Heat " + heatName(h) + " received into quarantine. Attach its certificate and review it before release.", "ok");
      e.target.reset();
      byId("heat-form-title").textContent = "Receive a heat";
      return load().then(function () { if (!editing) openReview(h.id); });
    }).catch(fail);
  });
  byId("heat-form").addEventListener("reset", function () {
    byId("heat-form-title").textContent = "Receive a heat";
    setTimeout(function () { byId("heat-form").elements.id.value = "0"; byId("h-receivedOn").value = state ? state.today : ""; });
  });

  byId("cert-file").addEventListener("change", function (e) {
    var file = e.target.files[0];
    if (!file || !reviewing) return;
    api("POST", "/api/heats/" + reviewing + "/cert", undefined, file, { "X-Filename": encodeURIComponent(file.name) })
      .then(function () { flash("Certificate attached and fingerprinted.", "ok"); e.target.value = ""; load(); })
      .catch(function (err) { e.target.value = ""; fail(err); });
  });

  document.querySelectorAll("[data-status]").forEach(function (b) {
    b.addEventListener("click", function () {
      var status = b.getAttribute("data-status");
      api("POST", "/api/heats/" + reviewing + "/status", {
        status: status,
        checks: { heatMarked: byId("chk-mark").checked, gradeMatchesOrder: byId("chk-grade").checked, resultsReviewed: byId("chk-results").checked },
        note: byId("review-note").value,
        on: state.today
      }).then(function (h) {
        flash("Heat " + heatName(h) + " is now " + h.status + ".", "ok");
        if (status === "released") closeReview();
        load();
      }).catch(fail);
    });
  });
  byId("review-close").addEventListener("click", closeReview);

  byId("job-form").addEventListener("submit", function (e) {
    e.preventDefault();
    var d = formData(e.target);
    d.id = Number(d.id) || 0;
    api("POST", "/api/jobs", d).then(function (j) {
      flash("Job " + j.jobNo + " saved.", "ok");
      e.target.reset();
      byId("job-form-title").textContent = "Open a job";
      load();
    }).catch(fail);
  });
  byId("job-form").addEventListener("reset", function () {
    byId("job-form-title").textContent = "Open a job";
    setTimeout(function () { byId("job-form").elements.id.value = "0"; });
  });

  byId("m-kind").addEventListener("change", drawFloor);
  byId("m-job").addEventListener("change", drawMoveHeats);
  byId("m-heat").addEventListener("change", drawMoveHeats);
  byId("move-form").addEventListener("submit", function (e) {
    e.preventDefault();
    var d = formData(e.target);
    var body = { kind: d.kind, on: d.on, heatId: Number(d.heatId) || 0, jobId: Number(d.jobId) || 0, note: d.note };
    if (d.kind === "made") body.parts = parseInt(d.parts, 10) || 0;
    else body.qty = d.qty.trim() || "0";
    api("POST", "/api/movements", body).then(function () {
      flash("Recorded.", "ok");
      byId("m-qty").value = ""; byId("m-parts").value = ""; byId("m-note").value = "";
      load();
    }).catch(fail);
  });

  byId("s-job").addEventListener("change", drawShipLines);
  byId("ship-form").addEventListener("submit", function (e) {
    e.preventDefault();
    var d = formData(e.target);
    var lines = [];
    document.querySelectorAll("#s-lines input[data-heat]").forEach(function (inp) {
      var n = parseInt(inp.value, 10);
      if (n > 0) lines.push({ heatId: Number(inp.getAttribute("data-heat")), parts: n });
    });
    var body = { shipNo: d.shipNo, jobId: Number(d.jobId) || 0, shippedOn: d.shippedOn, docRef: d.docRef, note: d.note, lines: lines,
      autoParts: lines.length ? 0 : (parseInt(d.autoParts, 10) || 0) };
    api("POST", "/api/shipments", body).then(function (s) {
      flash("Shipment " + s.shipNo + " recorded. Its traceability certificate and pack are in the list below.", "ok");
      e.target.reset();
      byId("s-shippedOn").value = state.today;
      load();
    }).catch(fail);
  });

  byId("t-find").addEventListener("input", function () { drawTraceSelect(); runTrace(); });
  byId("t-heat").addEventListener("change", runTrace);
  document.querySelector('[data-tab="trace"]').addEventListener("click", runTrace);

  byId("settings-form").addEventListener("submit", function (e) {
    e.preventDefault();
    var d = formData(e.target);
    d.retentionYears = parseInt(d.retentionYears, 10) || 0;
    api("PUT", "/api/settings", d).then(function () { flash("Settings saved.", "ok"); load(); }).catch(fail);
  });

  load().then(function () {
    if (!state) return;
    ["h-receivedOn", "m-on", "s-shippedOn"].forEach(function (id) { byId(id).value = state.today; });
  });
})();
