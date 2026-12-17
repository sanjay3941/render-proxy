"use strict";
const el = id => document.getElementById(id);
const set = (id, value) => { el(id).textContent = value; };
const number = new Intl.NumberFormat();
const clock = ms => new Date(ms).toLocaleTimeString();
const latency = n => n.toFixed(n < 10 ? 2 : 1) + " ms";
let token = "", timer, running, paused = false, historyPoints = [];

function bytes(n) {
  const scale = n < 1 ? 0 : Math.min(5, Math.floor(Math.log2(n) / 10));
  return +(n / (1024 ** scale)).toFixed(scale ? 2 : 0) + " " + ["B","KiB","MiB","GiB","TiB","PiB"][scale];
}
function duration(s) {
  const days = Math.floor(s/86400);
  const time = [Math.floor(s/3600)%24, Math.floor(s/60)%60, s%60];
  return (days ? days+"d " : "") + time.map(n => String(n).padStart(2,"0")).join(":");
}
function badge(node, status, text) {
  node.className = "badge " + status;
  node.textContent = text;
}
function draw() {
  const canvas = el("chart");
  const w = canvas.clientWidth, h = canvas.clientHeight;
  if (!w || !h) return;
  const scale = window.devicePixelRatio || 1;
  canvas.width = w * scale;
  canvas.height = h * scale;
  const ctx = canvas.getContext("2d");
  ctx.scale(scale,scale);
  const style = getComputedStyle(document.documentElement);
  const color = name => style.getPropertyValue("--"+name).trim();
  const peak = Math.max(4,...historyPoints.map(p=>Math.max(p.up,p.down)));
  const limit = 2 ** Math.ceil(Math.log2(peak));
  const left = 80, top = 10, width = w-left-12, height = h-36;
  ctx.font = "11px system-ui";
  ctx.fillStyle = color("muted");
  ctx.strokeStyle = color("line");
  for (let i=0; i<=4; i++) {
    const y = top + height * i/4;
    ctx.fillText(bytes(limit*(1-i/4))+"/s", 0, y+4, left-6);
    ctx.beginPath();
    ctx.moveTo(left,y);
    ctx.lineTo(w-12,y);
    ctx.stroke();
    if (width < 240 && i%2) continue;
    ctx.textAlign = "center";
    ctx.fillText(i===4 ? "Now" : (60-i*15)+"s",left+width*i/4,h-4);
    ctx.textAlign = "left";
  }
  if (!historyPoints.length) return;
  const end = historyPoints.at(-1).time;
  for (const key of ["down","up"]) {
    ctx.beginPath();
    const x = p => left+width*Math.max(0,1-(end-p.time)/60000);
    for (const p of historyPoints) ctx.lineTo(x(p),top+height*(1-p[key]/limit));
    ctx.lineWidth = 2;
    ctx.strokeStyle = color(key);
    ctx.setLineDash(key==="up" ? [5,4] : []);
    ctx.stroke();
    ctx.lineTo(w-12,top+height);
    ctx.lineTo(x(historyPoints[0]),top+height);
    const fade = ctx.createLinearGradient(0,top,0,top+height);
    fade.addColorStop(0,color(key)+"40");
    fade.addColorStop(1,color(key)+"05");
    ctx.fillStyle = fade;
    ctx.fill();
  }
}
function theme(mode) {
  document.documentElement.dataset.theme = mode;
  el("theme").querySelector("use").setAttribute("href",mode==="dark" ? "#sun" : "#moon");
  draw();
}
let preferred = matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
try { preferred = localStorage.getItem("theme") || preferred; } catch {}
theme(preferred);
el("theme").onclick = () => {
  const mode = document.documentElement.dataset.theme==="dark" ? "light" : "dark";
  theme(mode);
  try { localStorage.setItem("theme",mode); } catch {}
};
new ResizeObserver(draw).observe(el("chart"));

function render(d) {
  badge(el("connection"),"online","Connected");
  badge(el("status"),"online","Online");
  set("updated","Updated "+clock(Date.now()));
  set("total",number.format(d.total));
  set("successful",number.format(d.successful)+" successful");
  set("failed",number.format(d.failed)+" failed");
  set("average",d.total ? latency(d.averageMs) : "—");
  set("data",bytes(d.uploaded+d.downloaded));
  set("download","↓ "+bytes(d.downloaded));
  set("upload","↑ "+bytes(d.uploaded));
  set("connections",number.format(d.activeConnections));
  set("active",number.format(d.connections)+" open · "+number.format(d.active)+" in use by relay");
  el("proxyStatus").hidden = !d.proxyEnabled;
  el("serviceTable").hidden = !d.services.length;
  if (d.proxyEnabled) {
    set("tunnels",number.format(d.activeTunnels)+" active tunnels");
    set("totalLabel",d.services.length ? "Calls and tunnels" : "Tunnel attempts");
    set("timeLabel",d.services.length ? "Avg. latency" : "Avg. setup time");
    set("timeDetail",d.services.length ? "Relay calls and tunnel setup" : "Connecting to websites");
  }
  set("uptime",duration(d.uptime));
  set("cpu",d.cpu.toFixed(1)+"%");
  set("memory",bytes(d.memory));
  historyPoints = d.history;
  for (const key of ["down","up"]) set(key,bytes(historyPoints.at(-1)?.[key] || 0)+"/s");
  draw();
  set("available",d.services.filter(s=>s.status==="online").length+" of "+d.services.length+" online");
  const labels = Array.from(document.querySelectorAll("th"), th => th.textContent);
  const rows = d.services.map(s => {
    const tr = document.createElement("tr");
    tr.insertCell().textContent = s.name;
    const pill = document.createElement("span");
    badge(pill,s.status,s.status[0].toUpperCase()+s.status.slice(1));
    tr.insertCell().append(pill);
    tr.insertCell().textContent = s.code || "—";
    tr.insertCell().textContent = s.checked ? latency(s.latencyMs) : "—";
    tr.insertCell().textContent = number.format(s.requests);
    tr.insertCell().textContent = s.checked ? clock(s.checked*1000) : "—";
    Array.from(tr.cells).forEach((cell,i) => {cell.dataset.label = labels[i];});
    return tr;
  });
  el("services").replaceChildren(...rows);
}
function stop() {
  clearTimeout(timer);
  running?.abort();
  running = null;
}
function logout(message="") {
  stop();
  token = "";
  paused = false;
  historyPoints = [];
  el("token").value = "";
  el("login").hidden = false;
  el("dashboard").hidden = el("logout").hidden = true;
  el("access").querySelector("button").disabled = false;
  set("pause","Pause");
  set("error",message);
  el("error").hidden = !message;
  el("token").focus();
}
async function poll() {
  stop();
  const request = running = new AbortController();
  const timeout = setTimeout(()=>request.abort(),8000);
  try {
    const res = await fetch("/api/stats",{
      headers:{Authorization:"Bearer "+token}, signal:request.signal,
      cache:"no-store", redirect:"error", credentials:"omit"
    });
    if (running!==request) return;
    if (res.status===401) return logout("Invalid access token. Try again.");
    if (!res.ok) throw new Error(String(res.status));
    const data = await res.json();
    if (running!==request) return;
    el("login").hidden = true;
    el("dashboard").hidden = el("logout").hidden = false;
    render(data);
  } catch (e) {
    if (running!==request) return;
    if (!el("login").hidden) return logout(e.message==="429" ? "Too many attempts. Try again shortly." : "Could not connect to Relay. Try again.");
    badge(el("connection"),"offline","Reconnecting");
    badge(el("status"),"pending","Unknown");
  } finally {
    clearTimeout(timeout);
    if (request===running && token && !paused) timer = setTimeout(poll,2000);
  }
}
el("access").onsubmit = event => {
  event.preventDefault();
  token = el("token").value.trim();
  el("token").value = "";
  el("error").hidden = true;
  el("access").querySelector("button").disabled = true;
  poll();
};
el("logout").onclick = () => logout();
el("pause").onclick = () => {
  paused = !paused;
  set("pause",paused ? "Resume" : "Pause");
  if (paused) {
    stop();
    badge(el("connection"),"pending","Paused");
    badge(el("status"),"pending","Paused");
  } else poll();
};
window.addEventListener("pagehide",()=>logout());
