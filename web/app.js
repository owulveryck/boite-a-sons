const TYPES = {
  mp3: 'audio/mpeg', m4a: 'audio/mp4', aac: 'audio/aac', wav: 'audio/wav',
  ogg: 'audio/ogg', oga: 'audio/ogg', opus: 'audio/ogg', flac: 'audio/flac', webm: 'audio/webm',
};
const grid = document.getElementById('sounds');
const picker = document.getElementById('picker');
const editButton = document.getElementById('edit');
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

// --- Ajout de sons ---

async function addSound(path, data) {
  const name = path.split('/').pop().normalize('NFC');
  // Même nom = même son : un nouvel envoi remplace l'ancien.
  await saveSound({ id: name, name, type: TYPES[extension(name)], data });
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
  if (files.length) await addFiles(files);
});

// Glisser-déposer sur ordinateur.
document.addEventListener('dragover', (e) => { e.preventDefault(); document.body.classList.add('dropping'); });
document.addEventListener('dragleave', (e) => { if (!e.relatedTarget) document.body.classList.remove('dropping'); });
document.addEventListener('drop', async (e) => {
  e.preventDefault();
  document.body.classList.remove('dropping');
  if (e.dataTransfer.files.length) await addFiles([...e.dataTransfer.files]);
});

// --- Mode modification : toucher un son le supprime ---

let editing = false;
editButton.addEventListener('click', () => {
  editing = !editing;
  document.body.classList.toggle('editing', editing);
  editButton.textContent = editing ? 'Terminé' : 'Modifier';
  editButton.setAttribute('aria-pressed', editing);
  players.forEach((p) => p.pause());
});

// --- Boutons ---

let urls = [];
let players = [];

async function render() {
  const sounds = await allSounds();
  sounds.sort((a, b) => a.name.localeCompare(b.name, 'fr', { numeric: true }));
  players.forEach((p) => p.pause());
  urls.forEach((u) => URL.revokeObjectURL(u));
  urls = [];
  players = [];
  grid.replaceChildren(...sounds.map(soundButton));
  editButton.hidden = !sounds.length;
  if (!sounds.length) {
    if (editing) editButton.click();
    setStatus('Ajoutez un fichier audio, ou un zip de fichiers audio.');
  }
  return sounds.length;
}

function soundButton(sound, index) {
  const url = URL.createObjectURL(new Blob([sound.data], { type: sound.type }));
  urls.push(url);
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'sound';
  button.style.setProperty('--hue', (index * 137.5) % 360);
  const text = document.createElement('span');
  text.textContent = label(sound.name);
  button.append(text);

  let audio;
  button.addEventListener('click', async () => {
    if (editing) {
      if (confirm(`Supprimer « ${label(sound.name)} » ?`)) {
        await deleteSound(sound.id);
        await render();
        setStatus(`« ${label(sound.name)} » supprimé.`);
      }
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
    audio.currentTime = 0;
    audio.play().catch((err) => {
      if (err.name !== 'AbortError') setStatus(`Impossible de lire « ${label(sound.name)} » sur cet appareil.`);
    });
  });
  return button;
}

// --- Démarrage ---

if ('serviceWorker' in navigator) navigator.serviceWorker.register('sw.js');
navigator.storage?.persist?.();
await render();
