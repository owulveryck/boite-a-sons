const TYPES = {
  mp3: 'audio/mpeg', m4a: 'audio/mp4', aac: 'audio/aac', wav: 'audio/wav',
  ogg: 'audio/ogg', oga: 'audio/ogg', opus: 'audio/ogg', flac: 'audio/flac', webm: 'audio/webm',
};
const grid = document.getElementById('sounds');
const picker = document.getElementById('picker');
const editButton = document.getElementById('edit');
const shareButton = document.getElementById('share');
const shareBar = document.getElementById('sharebar');
const allButton = document.getElementById('all');
const sendButton = document.getElementById('send');
const boostButton = document.getElementById('boost');
const setStatus = (text) => { document.getElementById('status').textContent = text; };

// --- Stockage local (IndexedDB : localStorage est limité à environ 5 Mo) ---

const db = new Promise((resolve, reject) => {
  const req = indexedDB.open('boite-a-sons', 1);
  req.onupgradeneeded = () => req.result.createObjectStore('sounds', { keyPath: 'id' });
  req.onsuccess = () => resolve(req.result);
  req.onerror = () => reject(req.error);
});

async function store(mode, action) {
  const tx = (await db).transaction('sounds', mode);
  const req = action(tx.objectStore('sounds'));
  return new Promise((resolve, reject) => {
    tx.oncomplete = () => resolve(req.result);
    tx.onerror = tx.onabort = () => reject(tx.error);
  });
}
const allSounds = () => store('readonly', (s) => s.getAll());
const saveSound = (sound) => store('readwrite', (s) => s.put(sound));
const deleteSound = (id) => store('readwrite', (s) => s.delete(id));

// --- Noms de fichiers ---

const extension = (name) => (name.match(/\.(\w+)$/)?.[1] || '').toLowerCase();
const isAudio = (name) => extension(name) in TYPES;

function label(name) {
  const base = isAudio(name) ? name.replace(/\.\w+$/, '') : name;
  return base.replace(/[_-]+/g, ' ').trim() || name;
}
// Un son renommé garde le titre tel qu'il a été saisi.
const titleOf = (sound) => sound.title || label(sound.name);

// --- Lecture d'un zip (sans bibliothèque : DecompressionStream fait le deflate) ---

async function* unzip(file) {
  const buf = await file.arrayBuffer();
  const view = new DataView(buf);
  // Fin du répertoire central : dans les 64 Ko + 22 octets de la fin du fichier.
  let end = -1;
  for (let i = buf.byteLength - 22; i >= Math.max(0, buf.byteLength - 65557); i--) {
    if (view.getUint32(i, true) === 0x06054b50) { end = i; break; }
  }
  if (end < 0) throw new Error('ce n’est pas un zip valide');

  const count = view.getUint16(end + 10, true);
  let pos = view.getUint32(end + 16, true);
  const decoder = new TextDecoder();
  for (let n = 0; n < count; n++) {
    if (view.getUint32(pos, true) !== 0x02014b50) throw new Error('zip endommagé');
    const method = view.getUint16(pos + 10, true);
    const size = view.getUint32(pos + 20, true);
    const nameLength = view.getUint16(pos + 28, true);
    const extraLength = view.getUint16(pos + 30, true);
    const commentLength = view.getUint16(pos + 32, true);
    const local = view.getUint32(pos + 42, true);
    const path = decoder.decode(new Uint8Array(buf, pos + 46, nameLength));
    pos += 46 + nameLength + extraLength + commentLength;

    const start = local + 30 + view.getUint16(local + 26, true) + view.getUint16(local + 28, true);
    const raw = new Blob([new Uint8Array(buf, start, size)]);
    yield {
      path,
      data: async () => {
        if (method === 0) return raw.arrayBuffer();
        if (method === 8) {
          return new Response(raw.stream().pipeThrough(new DecompressionStream('deflate-raw'))).arrayBuffer();
        }
        throw new Error('compression non gérée');
      },
    };
  }
}

// --- Écriture d'un zip (sans compression : l'audio est déjà compressé) ---

const CRC = Uint32Array.from({ length: 256 }, (_, n) => {
  for (let k = 0; k < 8; k++) n = n & 1 ? 0xedb88320 ^ (n >>> 1) : n >>> 1;
  return n;
});
function crc32(bytes) {
  let crc = ~0;
  for (const b of bytes) crc = CRC[(crc ^ b) & 255] ^ (crc >>> 8);
  return ~crc >>> 0;
}

function zip(files) {
  const now = new Date();
  const time = (now.getHours() << 11) | (now.getMinutes() << 5) | (now.getSeconds() >> 1);
  const date = ((now.getFullYear() - 1980) << 9) | ((now.getMonth() + 1) << 5) | now.getDate();
  const body = [];
  const directory = [];
  let offset = 0;
  let directorySize = 0;
  for (const { name, data } of files) {
    const path = new TextEncoder().encode(name);
    // Champs communs aux deux en-têtes ; 0x0800 : nom en UTF-8.
    const common = new DataView(new ArrayBuffer(26));
    common.setUint16(0, 20, true);
    common.setUint16(2, 0x0800, true);
    common.setUint16(6, time, true);
    common.setUint16(8, date, true);
    common.setUint32(10, crc32(new Uint8Array(data)), true);
    common.setUint32(14, data.byteLength, true);
    common.setUint32(18, data.byteLength, true);
    common.setUint16(22, path.length, true);
    const tail = new DataView(new ArrayBuffer(14)); // commentaire, disque, attributs, position
    tail.setUint32(10, offset, true);
    body.push('PK\x03\x04', common, path, data);
    directory.push('PK\x01\x02\x14\x00', common, tail, path);
    offset += 30 + path.length + data.byteLength;
    directorySize += 46 + path.length;
  }
  const end = new DataView(new ArrayBuffer(18));
  end.setUint16(4, files.length, true);
  end.setUint16(6, files.length, true);
  end.setUint32(8, directorySize, true);
  end.setUint32(12, offset, true);
  return new Blob([...body, ...directory, 'PK\x05\x06', end]);
}

// --- Ajout de sons ---

async function addSound(path, data) {
  const name = path.split('/').pop().normalize('NFC');
  // Même nom = même son : un nouvel envoi remplace l'ancien, qui garde son titre et sa couleur.
  await saveSound({ ...sounds.find((s) => s.id === name), id: name, name, type: TYPES[extension(name)], data });
}

async function addFiles(files) {
  let added = 0;
  const ignored = [];
  for (const file of files) {
    try {
      if (extension(file.name) === 'zip') {
        for await (const entry of unzip(file)) {
          const base = entry.path.split('/').pop();
          if (entry.path.endsWith('/') || entry.path.startsWith('__MACOSX/') || base.startsWith('.')) continue;
          if (!isAudio(base)) { ignored.push(base); continue; }
          setStatus(`Ajout de « ${label(base)} »…`);
          await addSound(entry.path, await entry.data());
          added++;
        }
      } else if (isAudio(file.name)) {
        await addSound(file.name, await file.arrayBuffer());
        added++;
      } else {
        ignored.push(file.name);
      }
    } catch (err) {
      ignored.push(`${file.name} (${err.message})`);
    }
  }
  await render();
  const parts = [`${added} son${added > 1 ? 's' : ''} ajouté${added > 1 ? 's' : ''}.`];
  if (ignored.length) parts.push(`Ignoré : ${ignored.join(', ')}.`);
  setStatus(parts.join(' '));
}

picker.addEventListener('change', async () => {
  const files = [...picker.files];
  picker.value = '';
  addDialog.close();
  if (files.length) await addFiles(files);
});

// --- Ajout depuis une adresse : le serveur de répliques, ou directement un mp3 ou un zip ---

const addDialog = document.getElementById('adddialog');
const urlInput = document.getElementById('url');
const fetchButton = document.getElementById('fetch');
const remote = document.getElementById('remote');
const importButton = document.getElementById('import');
const setRemoteStatus = (text) => { document.getElementById('remotestatus').textContent = text; };
let remoteSounds = []; // { name, url, box }

document.getElementById('add').addEventListener('click', () => {
  setMode('');
  remoteSounds = [];
  remote.replaceChildren();
  setRemoteStatus('');
  showImport();
  urlInput.value = localStorage.getItem('url') || '';
  addDialog.showModal();
});
document.getElementById('closeadd').addEventListener('click', () => addDialog.close());

async function download(url) {
  let res;
  try {
    res = await fetch(url, { cache: 'no-cache' });
  } catch {
    throw new Error('serveur injoignable. Êtes-vous sur le même réseau, et son certificat est-il installé ?');
  }
  if (!res.ok) throw new Error(`le serveur répond ${res.status}`);
  return res;
}

function showImport() {
  const count = remoteSounds.filter((s) => s.box.checked).length;
  importButton.hidden = !remoteSounds.length;
  importButton.disabled = !count;
  importButton.textContent = `Importer (${count})`;
}

document.getElementById('urlform').addEventListener('submit', async (e) => {
  e.preventDefault();
  fetchButton.disabled = true;
  remoteSounds = [];
  remote.replaceChildren();
  showImport();
  setRemoteStatus('Recherche…');
  try {
    const text = urlInput.value.trim();
    const url = new URL(/^https?:/i.test(text) ? text : `https://${text}`);
    const file = decodeURIComponent(url.pathname.split('/').pop());
    if (extension(file) === 'zip' || isAudio(file)) {
      const data = await (await download(url)).blob();
      addDialog.close();
      await addFiles([new File([data], file)]);
      return;
    }
    const list = await (await download(new URL('/samples/index.json', url))).json();
    localStorage.setItem('url', text);
    const known = new Set(sounds.map((s) => s.id));
    remoteSounds = list.filter((s) => isAudio(s.name)).map(({ name }) => {
      const box = document.createElement('input');
      box.type = 'checkbox';
      box.addEventListener('change', showImport);
      const line = document.createElement('label');
      line.append(box, label(name) + (known.has(name.normalize('NFC')) ? ' (déjà ajouté)' : ''));
      remote.append(line);
      return { name, box, url: new URL(`/samples/${encodeURIComponent(name)}`, url) };
    });
    setRemoteStatus(remoteSounds.length ? 'Cochez les sons à importer.' : 'Aucun son sur ce serveur.');
    showImport();
  } catch (err) {
    setRemoteStatus(`Impossible de lire cette adresse : ${err.message}`);
  } finally {
    fetchButton.disabled = false;
  }
});

importButton.addEventListener('click', async () => {
  importButton.disabled = true;
  const chosen = remoteSounds.filter((s) => s.box.checked);
  try {
    const files = [];
    for (const { name, url } of chosen) {
      setRemoteStatus(`Téléchargement de « ${label(name)} »…`);
      files.push(new File([await (await download(url)).blob()], name));
    }
    addDialog.close();
    await addFiles(files);
  } catch (err) {
    setRemoteStatus(`Import interrompu : ${err.message}`);
    importButton.disabled = false;
  }
});

// Glisser-déposer sur ordinateur.
document.addEventListener('dragover', (e) => { e.preventDefault(); document.body.classList.add('dropping'); });
document.addEventListener('dragleave', (e) => { if (!e.relatedTarget) document.body.classList.remove('dropping'); });
document.addEventListener('drop', async (e) => {
  e.preventDefault();
  document.body.classList.remove('dropping');
  if (e.dataTransfer.files.length) await addFiles([...e.dataTransfer.files]);
});

// --- Modes : en modification, chaque son a une croix, et le bandeau agit sur celui qu'on touche ; en partage, on en sélectionne plusieurs ---

let mode = ''; // '', 'editing' ou 'sharing'
const selected = new Set();
let current; // son choisi en modification

function setMode(next) {
  mode = next;
  selected.clear();
  current = undefined;
  document.body.classList.toggle('editing', mode === 'editing');
  document.body.classList.toggle('sharing', mode === 'sharing');
  // L'icône suit aria-pressed (voir style.css).
  editButton.title = mode === 'editing' ? 'Terminé' : 'Modifier';
  editButton.setAttribute('aria-pressed', mode === 'editing');
  shareButton.title = mode === 'sharing' ? 'Annuler' : 'Partager';
  shareButton.setAttribute('aria-pressed', mode === 'sharing');
  shareBar.hidden = mode !== 'sharing';
  editBar.hidden = mode !== 'editing';
  setStatus({ editing: 'Touchez un son pour changer sa couleur ou son nom, ou sa croix pour le supprimer.', sharing: 'Touchez les sons à partager.' }[mode] || '');
  players.forEach((p) => p.pause());
  showSelection();
}
editButton.addEventListener('click', () => setMode(mode === 'editing' ? '' : 'editing'));
shareButton.addEventListener('click', () => setMode(mode === 'sharing' ? '' : 'sharing'));

// Un appui long sur un son passe en modification.
let hold; // minuterie de l'appui en cours
let held = false; // l'appui a été long : le clic qui suit le relâchement est ignoré
let holdX, holdY;
document.addEventListener('pointerdown', () => { clearTimeout(hold); held = false; }, true);
grid.addEventListener('pointerdown', (e) => {
  const button = e.target.closest('.sound');
  if (mode || e.button !== 0 || !e.isPrimary || !button) return;
  holdX = e.clientX;
  holdY = e.clientY;
  hold = setTimeout(() => {
    held = true;
    setMode('editing');
    choose(sounds.find((s) => buttons.get(s.id) === button));
  }, 500);
});
grid.addEventListener('pointermove', (e) => {
  if (Math.hypot(e.clientX - holdX, e.clientY - holdY) > 10) clearTimeout(hold);
});
for (const type of ['pointerup', 'pointercancel', 'pointerleave']) grid.addEventListener(type, () => clearTimeout(hold));
grid.addEventListener('contextmenu', (e) => e.preventDefault()); // menu d'Android sur appui long
document.addEventListener('click', (e) => {
  if (!held) return;
  held = false;
  e.stopPropagation();
}, true);

// Retour à la normale : « Terminé », la coche en haut, toucher à côté des sons, ou Échap.
document.getElementById('done').addEventListener('click', () => setMode(''));
document.addEventListener('click', (e) => {
  if (mode === 'editing' && !e.target.closest('.cell, header, footer, dialog')) setMode('');
});
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && mode === 'editing' && !document.querySelector('dialog[open]')) setMode('');
});

const editBar = document.getElementById('editbar');
const palette = document.getElementById('palette');
const renameButton = document.getElementById('rename');
const color = (hue, chroma = 0.15) => `oklch(0.5 ${chroma} ${hue})`;
const COLORS = {
  Rouge: color(25), Orange: color(55), Olive: color(105), Vert: color(145),
  Turquoise: color(200), Bleu: color(255), Violet: color(300), Rose: color(350), Gris: color(0, 0),
};
const swatches = Object.entries(COLORS).map(([name, value]) => {
  const swatch = document.createElement('button');
  swatch.type = 'button';
  swatch.title = name;
  swatch.setAttribute('aria-label', name);
  swatch.style.setProperty('--color', value);
  swatch.addEventListener('click', async () => {
    const sound = current;
    sound.color = value;
    buttons.get(sound.id).style.setProperty('--color', value);
    choose(sound);
    try {
      await saveSound(sound);
    } catch (err) {
      setStatus(`Impossible d’enregistrer la couleur : ${err.message}`);
    }
  });
  palette.append(swatch);
  return { swatch, value };
});

function choose(sound) {
  current = sound;
  showSelection();
}
renameButton.addEventListener('click', () => askTitle(current));

async function removeSound(sound) {
  if (!confirm(`Supprimer « ${titleOf(sound)} » ?`)) return;
  await deleteSound(sound.id);
  if (current?.id === sound.id) current = undefined;
  await render();
  setStatus(`« ${titleOf(sound)} » supprimé.`);
}

const renameDialog = document.getElementById('renamedialog');
const titleInput = document.getElementById('title');
const setRenameStatus = (text) => { document.getElementById('renamestatus').textContent = text; };
let renaming;

function askTitle(sound) {
  renaming = sound;
  titleInput.value = titleOf(sound);
  setRenameStatus('');
  renameDialog.showModal();
  titleInput.select();
}
document.getElementById('closerename').addEventListener('click', () => renameDialog.close());

document.getElementById('renameform').addEventListener('submit', async (e) => {
  e.preventDefault();
  const title = titleInput.value.trim().normalize('NFC');
  // Le titre devient aussi le nom du fichier, utilisé pour le partage.
  const base = title.replace(/[\/\\:*?"<>|]+/g, '-').replace(/^[.\s]+/, '');
  if (!base) { setRenameStatus('Donnez un nom à ce son.'); return; }
  const name = `${base}.${extension(renaming.name)}`;
  if (sounds.some((s) => s.id !== renaming.id && (s.id === name || titleOf(s) === title))) {
    setRenameStatus('Un autre son porte déjà ce nom.');
    return;
  }
  try {
    const old = renaming.id;
    await store('readwrite', (s) => {
      if (name !== old) s.delete(old);
      return s.put({ ...renaming, id: name, name, title });
    });
  } catch (err) {
    setRenameStatus(`Impossible de renommer ce son : ${err.message}`);
    return;
  }
  renameDialog.close();
  current = { id: name }; // render() retrouve le son sous son nouveau nom
  await render();
  setStatus(`Son renommé en « ${title} ».`);
});

// --- Partage ---

function showSelection() {
  for (const [id, button] of buttons) {
    if (mode) button.setAttribute('aria-pressed', mode === 'sharing' ? selected.has(id) : id === current?.id);
    else button.removeAttribute('aria-pressed');
  }
  for (const { swatch, value } of swatches) {
    swatch.disabled = !current;
    swatch.setAttribute('aria-pressed', current?.color === value);
  }
  renameButton.disabled = !current;
  sendButton.disabled = !selected.size;
  sendButton.textContent = selected.size ? `Envoyer (${selected.size})` : 'Envoyer';
  allButton.textContent = selected.size === sounds.length ? 'Aucun' : 'Tout';
}

allButton.addEventListener('click', () => {
  const all = selected.size === sounds.length;
  selected.clear();
  if (!all) sounds.forEach((s) => selected.add(s.id));
  showSelection();
});

sendButton.addEventListener('click', async () => {
  // Pas d'attente avant share() : le navigateur l'exige dans la foulée du clic.
  const file = new File([zip(sounds.filter((s) => selected.has(s.id)))], 'sons.zip', { type: 'application/zip' });
  if (navigator.canShare?.({ files: [file] })) {
    try {
      await navigator.share({ files: [file] });
      setMode('');
      return;
    } catch (err) {
      if (err.name === 'AbortError') return; // partage annulé : on garde la sélection
      // Certains navigateurs n'acceptent pas les zip : on le télécharge.
    }
  }
  const link = document.createElement('a');
  link.href = URL.createObjectURL(file);
  link.download = file.name;
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 60000);
  setMode('');
  setStatus('Ce navigateur ne sait pas partager un zip : « sons.zip » a été téléchargé, joignez-le à votre message.');
});

// --- « À fond » ---
// Une page ne peut pas toucher au volume de l'appareil : on amplifie le son lui-même,
// avec un limiteur pour éviter la saturation.

let boost = false;
let context;
let loud; // entrée de l'amplificateur
const sources = new WeakMap(); // lecteur → sa source Web Audio (une seule possible, définitive)

function route(audio) {
  if (!boost && !sources.has(audio)) return; // lecture directe, sans Web Audio
  if (!context) {
    // Sur iPhone, sinon, le bouton silencieux couperait aussi le son.
    if (navigator.audioSession) navigator.audioSession.type = 'playback';
    context = new AudioContext();
    loud = new GainNode(context, { gain: 8 });
    loud.connect(new DynamicsCompressorNode(context, { threshold: -10, knee: 0, ratio: 20, attack: 0.002, release: 0.1 }))
      .connect(context.destination);
  }
  if (context.state !== 'running') context.resume();
  if (!sources.has(audio)) sources.set(audio, context.createMediaElementSource(audio));
  const source = sources.get(audio);
  source.disconnect();
  source.connect(boost ? loud : context.destination);
}

boostButton.addEventListener('click', () => {
  boost = !boost;
  boostButton.setAttribute('aria-pressed', boost);
  players.filter((p) => !p.paused).forEach(route); // effet immédiat sur le son en cours
});

// --- Boutons ---

let sounds = [];
let urls = [];
let players = [];
const buttons = new Map(); // id du son → bouton

async function render() {
  sounds = await allSounds();
  sounds.sort((a, b) => a.name.localeCompare(b.name, 'fr', { numeric: true }));
  current = sounds.find((s) => s.id === current?.id);
  players.forEach((p) => p.pause());
  urls.forEach((u) => URL.revokeObjectURL(u));
  urls = [];
  players = [];
  buttons.clear();
  grid.replaceChildren(...sounds.map(soundCell));
  editButton.hidden = shareButton.hidden = boostButton.hidden = !sounds.length;
  showSelection();
  if (!sounds.length) {
    if (mode) setMode('');
    setStatus('Ajoutez un fichier audio, ou un zip de fichiers audio.');
  }
  return sounds.length;
}

function soundCell(sound, index) {
  const url = URL.createObjectURL(new Blob([sound.data], { type: sound.type }));
  urls.push(url);
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'sound';
  button.style.setProperty('--color', sound.color || color((index * 137.5) % 360));
  const text = document.createElement('span');
  text.textContent = titleOf(sound);
  button.append(text);
  buttons.set(sound.id, button);
  const cross = document.createElement('button');
  cross.type = 'button';
  cross.className = 'cross';
  cross.setAttribute('aria-label', `Supprimer « ${titleOf(sound)} »`);
  cross.addEventListener('click', () => removeSound(sound));
  const cell = document.createElement('div');
  cell.className = 'cell';
  cell.append(button, cross);

  let audio;
  button.addEventListener('click', () => {
    if (mode === 'sharing') {
      if (!selected.delete(sound.id)) selected.add(sound.id);
      showSelection();
      return;
    }
    if (mode === 'editing') {
      choose(sound);
      return;
    }
    if (!audio) {
      audio = new Audio(url);
      audio.onplaying = () => button.classList.add('playing');
      audio.onended = audio.onpause = () => button.classList.remove('playing');
      players.push(audio);
    }
    if (!audio.paused) {
      audio.pause();
      audio.currentTime = 0;
      return;
    }
    // Un seul son à la fois : le nouveau remplace celui en cours.
    players.forEach((p) => p.pause());
    route(audio);
    audio.currentTime = 0;
    audio.play().catch((err) => {
      if (err.name !== 'AbortError') setStatus(`Impossible de lire « ${titleOf(sound)} » sur cet appareil.`);
    });
  });
  return cell;
}

// --- Démarrage ---

if ('serviceWorker' in navigator) navigator.serviceWorker.register('sw.js');
navigator.storage?.persist?.();
await render();
