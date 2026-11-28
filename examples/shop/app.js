// Northwind Coffee: a tiny sample shop for flagtop.
// It reads its feature flags from Flagsmith every few seconds, so a flag
// flipped in flagtop (or on the Flagsmith website) shows up here by itself.
//
// Flags used here: dark_mode, maintenance_banner, experiment_hero_headline,
// search_autocomplete, feature_tour, recommendations_engine,
// new_checkout_flow, payment_paypal_button, referral_program,
// gdpr_cookie_banner_v2, chat_support_widget. The other demo flags are
// deliberately not used, so flagtop's Stale screen can find them.

const cfg = window.FLAGTOP_SHOP || {};
const envNames = Object.keys(cfg.environments || {});
let env = new URLSearchParams(location.search).get("env") || cfg.defaultEnvironment || envNames[envNames.length - 1];
let flags = {};          // flag name -> { enabled, value }
let lastSeen = "";

function hasFeature(name) { return !!(flags[name] && flags[name].enabled); }
function getValue(name) { return flags[name] ? flags[name].value : null; }

async function loadFlags() {
  const key = (cfg.environments || {})[env];
  const status = document.getElementById("status");
  if (!key) { status.textContent = "no environments configured: run scripts/shop.sh"; status.className = "status err"; return; }
  try {
    const res = await fetch(cfg.apiUrl.replace(/\/$/, "") + "/api/v1/flags/",
      { headers: { "X-Environment-Key": key }, signal: AbortSignal.timeout(5000) });
    if (!res.ok) throw new Error("HTTP " + res.status);
    const next = {};
    for (const f of await res.json()) next[f.feature.name] = { enabled: f.enabled, value: f.feature_state_value };
    const sig = JSON.stringify(next);
    if (sig !== lastSeen) { const first = lastSeen === ""; lastSeen = sig; const old = flags; flags = next; render(first ? null : old); }
    status.textContent = "live · checked " + new Date().toLocaleTimeString();
    status.className = "status";
  } catch (e) {
    status.textContent = "can't reach Flagsmith at " + cfg.apiUrl + " (" + e.message + ")";
    status.className = "status err";
  }
}

const products = [
  { name: "Highland Morning", note: "Bright, citrus, honey", price: 14, emoji: "☀️", tint: "#fde9c8" },
  { name: "Night Owl", note: "Dark chocolate, smoky", price: 16, emoji: "🌙", tint: "#e3ddf7" },
  { name: "Garden Decaf", note: "Soft, nutty, low acid", price: 13, emoji: "🌿", tint: "#d9f0de" },
];
let cart = 0;

// show(el, on): set visibility and flash the element when it changes
function show(id, on, old) {
  const el = document.getElementById(id);
  const was = !el.hidden;
  el.hidden = !on;
  if (old && was !== on && on) flash(el);
}
function flash(el) { el.classList.remove("changed"); void el.offsetWidth; el.classList.add("changed"); }

function render(old) {
  document.body.classList.toggle("dark", hasFeature("dark_mode"));
  show("maintenance", hasFeature("maintenance_banner"), old);

  const h = document.getElementById("headline");
  const headline = hasFeature("experiment_hero_headline") ? "Coffee that ships the day it's roasted." : "Fresh coffee, delivered.";
  if (h.textContent !== headline) { h.textContent = headline; if (old) flash(h); }

  show("tour", hasFeature("feature_tour"), old);
  show("recs", hasFeature("recommendations_engine"), old);

  const co = document.getElementById("checkout");
  const fast = hasFeature("new_checkout_flow");
  const label = fast ? "⚡ Checkout in one click" : "Proceed to checkout";
  if (co.textContent !== label) { co.textContent = label; co.className = fast ? "checkout-new" : "checkout-old"; if (old) flash(co); }

  show("paypal", hasFeature("payment_paypal_button"), old);

  // referral_program carries a value: {"limit": 200} = credits per invite
  const ref = document.getElementById("referral");
  let limit = 0;
  try { limit = JSON.parse(getValue("referral_program") || "{}").limit || 0; } catch (_) { limit = 0; }
  ref.textContent = "🎁 Invite a friend and you both get " + limit + " credits.";
  show("referral", hasFeature("referral_program") && limit > 0, old);

  show("cookies", hasFeature("gdpr_cookie_banner_v2") && !sessionStorage.getItem("cookies-ok"), old);
  show("chat", hasFeature("chat_support_widget"), old);
  renderEnvs();
}

function renderEnvs() {
  const box = document.getElementById("envs");
  box.innerHTML = "";
  for (const name of envNames) {
    const b = document.createElement("button");
    b.textContent = name;
    b.className = name === env ? "on" : "";
    b.onclick = () => { env = name; lastSeen = ""; history.replaceState(null, "", "?env=" + encodeURIComponent(name)); loadFlags(); };
    box.appendChild(b);
  }
}

function renderProducts() {
  const grid = document.getElementById("products");
  grid.innerHTML = products.map((p, i) => `
    <article class="card">
      <div class="swatch" style="background:${p.tint}">${p.emoji}</div>
      <h3>${p.name}</h3><p>${p.note}</p>
      <div class="row"><span class="price">€${p.price}</span><button class="add" data-i="${i}">Add</button></div>
    </article>`).join("");
  grid.onclick = (e) => { if (e.target.matches(".add")) { cart++; document.getElementById("cart-count").textContent = cart; } };
  document.getElementById("rec-row").innerHTML = ["Pour-over kit", "Ceramic mug", "Grinder", "Sampler box"].map(x => `<span class="rec">${x}</span>`).join("");
}

function setupSearch() {
  const input = document.getElementById("search"), list = document.getElementById("suggest");
  input.addEventListener("input", () => {
    const q = input.value.trim().toLowerCase();
    if (!hasFeature("search_autocomplete") || !q) { list.hidden = true; return; }
    const hits = products.filter(p => p.name.toLowerCase().includes(q) || p.note.toLowerCase().includes(q));
    list.innerHTML = hits.map(p => `<li>${p.emoji} ${p.name}</li>`).join("") || "<li>No matches</li>";
    list.hidden = false;
  });
  input.addEventListener("blur", () => setTimeout(() => { list.hidden = true; }, 150));
}

document.getElementById("cookies-ok").onclick = () => { sessionStorage.setItem("cookies-ok", "1"); document.getElementById("cookies").hidden = true; };
renderProducts();
setupSearch();
renderEnvs();
loadFlags();
setInterval(loadFlags, (cfg.refreshSeconds || 3) * 1000);
