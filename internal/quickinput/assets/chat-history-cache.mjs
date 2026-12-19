import {targetKey} from './chat-participants.mjs';

const idleLimit = 24 * 60 * 60 * 1000;
const freshFor = 30_000;
const MiB = 1024 * 1024;
const encoder = new TextEncoder();
const sizeOf = value => encoder.encode(JSON.stringify(value)).length;
const topicKey = (address, id) => JSON.stringify([targetKey(address), id]);

// The page owns these entries. Taking a conversation transfers its message
// objects back to the active window; two views never mutate the same snapshot.
class RecentEntries {
  constructor(count, bytes, now) {
    this.count = count;
    this.bytes = bytes;
    this.now = now;
    this.entries = new Map();
    this.used = 0;
  }

  delete(key) {
    const old = this.entries.get(key);
    if (old) this.used -= old.bytes;
    this.entries.delete(key);
  }

  get(key, take = false) {
    const entry = this.entries.get(key);
    if (!entry) return;
    this.delete(key);
    const now = this.now();
    if (now - entry.usedAt >= idleLimit) return;
    if (!take) this.put(key, entry);
    return entry.value;
  }

  put(key, entry) {
    this.delete(key);
    if (entry.bytes > this.bytes) return;
    this.entries.set(key, {...entry, usedAt:this.now()});
    this.used += entry.bytes;
    while (this.entries.size > this.count || this.used > this.bytes) {
      this.delete(this.entries.keys().next().value);
    }
  }

  removeWhere(matches) {
    for (const [key, entry] of this.entries) if (matches(entry)) this.delete(key);
  }
}

export function createHistoryCache(now = Date.now) {
  const topics = new RecentEntries(32, 16 * MiB, now);
  const thumbnails = new RecentEntries(1024, 16 * MiB, now);
  const summaries = new RecentEntries(64, 2 * MiB, now);
  const directoryKey = (address, relation) => JSON.stringify([targetKey(address), relation]);
  const imageKey = (address, id, image) => JSON.stringify([targetKey(address), id, image]);
  let scopes = new Map();

  function forget(address, id) {
    const matches = entry => entry.address.node_id === address.node_id &&
      (!address.role_id || targetKey(address) === targetKey(entry.address));
    const topicMatches = entry => matches(entry) && (!id || entry.id === id);
    topics.removeWhere(topicMatches);
    thumbnails.removeWhere(topicMatches);
    summaries.removeWhere(entry => matches(entry) && (!id || entry.value.some(row => row.id === id)));
  }

  return {
    save(address, id, snapshot) {
      topics.put(topicKey(address,id), {address, id, value:snapshot, bytes:sizeOf(snapshot)});
    },
    take(address, id) {
      return topics.get(topicKey(address,id), true);
    },
    rememberList(address, relation, entries) {
      const value = entries.map(entry => ({...entry}));
      summaries.put(directoryKey(address,relation), {address, value, bytes:sizeOf(value)});
    },
    list(address, relation) {
      return summaries.get(directoryKey(address,relation))?.map(entry => ({...entry})) ?? [];
    },
    thumbnail(address, id, image) {
      return thumbnails.get(imageKey(address,id,image));
    },
    rememberThumbnail(address, id, image, blob) {
      thumbnails.put(imageKey(address,id,image), {address, id, value:blob, bytes:blob.size});
    },
    // Only a complete local directory describes membership. A slow peer's
    // missing role list, or a renamed node, says nothing about that relation.
    changedMembers(nodes) {
      const next = new Map(nodes.map(node => [node.node_id, node.history_scope]));
      const changed = [];
      for (const [node, scope] of scopes) {
        if (!next.has(node) || next.get(node) !== scope) changed.push(node);
      }
      // Local pages also contain incoming chats whose membership changed.
      // A previously empty former-membership page can now have matches.
      if (changed.length) summaries.removeWhere(() => true);
      scopes = next;
      return changed;
    },
    forget,
    clear() {
      for (const store of [topics, thumbnails, summaries]) store.removeWhere(() => true);
      scopes.clear();
    },
  };
}

// Never extend this interval on a cache hit. Version alone doesn't describe
// late media, tool progress, or whether the user actually saw a new reply.
export function canReuseHistory(stamp, entry, turn, now = Date.now()) {
  if (!stamp?.stable || !stamp.revision || !entry || entry.unread || entry.active ||
      entry.access_closed || entry.role_archived || entry.state !== 'ready') return false;
  if (now < stamp.at || now - stamp.at >= freshFor || entry.activity_seq > stamp.seq) return false;
  return turn ? turn.operation_id === stamp.operation && turn.run === 'completed' &&
    turn.persistence === 'saved' : !stamp.operation;
}
