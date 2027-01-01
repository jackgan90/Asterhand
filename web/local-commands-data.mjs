import {editorOperation, newOperationID} from './sharedassets/live-editors.mjs';
import {t} from './sharedweb/i18n.mjs';

const conflict = () => Object.assign(new Error(t('err.localcmd.list_updated')), {
  code: 'conflict', messageKey: 'err.localcmd.list_updated',
});

// Search and select-all cover the whole directory. Only summaries cross the
// transport here, and the client publishes them together at one revision.
export async function commandDirectory(request, signal) {
  const commands = [];
  let revision = '', total = 0;
  do {
    const page = await request('commands.list_page', {offset: commands.length, revision, limit: 200}, signal);
    if (signal?.aborted) throw signal.reason;
    if (!page.revision || revision && (page.revision !== revision || total !== page.total)) throw conflict();
    revision = page.revision;
    total = page.total;
    commands.push(...page.items);
    if (!page.next_offset) break;
    if (!page.items.length || page.next_offset !== commands.length || page.next_offset >= total) throw conflict();
  } while (commands.length < total);
  if (commands.length !== total) throw conflict();
  return {commands, revision};
}

export async function commandRunStates(request, ids, signal) {
  const runs = {};
  for (let i = 0; i < ids.length; i += 256) {
    const result = await request('commands.state', {ids: ids.slice(i, i + 256)}, signal);
    if (signal?.aborted) throw signal.reason;
    Object.assign(runs, result.runs);
  }
  return runs;
}

function receipt(result) {
  if (result?.receipt?.state !== 'completed' || !result.command_id || !result.revision) {
    throw Object.assign(new Error(t('web.commands.uncertain')), {code: 'result_unknown', messageKey: 'web.commands.uncertain'});
  }
  return result;
}

// Preserve an uncertain write's exact operation identity for explicit retries.
// The broker supplies its own child ID for drafts_commit.
export function commandData({admin, api, post}) {
  const request = admin?.request;
  let pending;
  async function write(command, remove, external, catalog) {
    const {id, revision, ...fields} = command;
    if (external) {
      const send = request ? (_url, body) => request('automation.human_call', body) : post;
      const saved = await editorOperation(send, id ? 'commands_patch' : 'commands_create', external,
        id ? {...fields, command_id: id, expected_revision: revision} : fields);
      return {id: saved.command_id, revision: saved.revision};
    }
    if (!request) {
      // Older standalone browser integrations pass only api/post and use the
      // original snapshot contract. Both current application shells pass admin.
      const result = await post(remove ? '/api/local-commands/delete' : '/api/local-commands', remove ?
        {id, revision: catalog.revision} : {revision: catalog.revision, command});
      return remove ? {catalog: result} : result;
    }
    const op = remove ? 'commands.delete' : 'commands.save';
    const body = remove ? {id, expected_revision: revision} : {command, expected_revision: revision};
    const key = JSON.stringify([op, body]);
    if (pending && pending.key !== key) throw Object.assign(new Error(t('web.commands.uncertain')), {code: 'result_unknown', messageKey: 'web.commands.uncertain'});
    pending ??= {key, operation_id: newOperationID()};
    try {
      const saved = receipt(await request(op, {...body, operation_id: pending.operation_id}));
      pending = undefined;
      return {id: saved.command_id, revision: saved.revision};
    } catch (error) {
      if (error.code !== 'result_unknown' && (error.code || error.status >= 400 && error.status < 500)) pending = undefined;
      throw error;
    }
  }
  return {
    list: signal => request ? commandDirectory(request, signal) : api('/api/local-commands'),
    get: (id, catalog, signal) => request ? request('commands.get', {id}, signal) :
      catalog.commands.find(item => item.id === id),
    runs: async (ids, signal) => request ? commandRunStates(request, ids, signal) :
      (await api('/api/local-commands/state')).runs ?? {},
    browse: signal => request ? request('commands.pick_script', {}, signal) :
      api('/api/local-commands/browse', {method:'POST', body:'{}', signal}),
    batch: (path, body) => request ? request('commands.delete_batch', body) : post(path, body),
    run: (action, body) => request ? request(action === 'logs' ? 'commands.open_logs' : 'commands.stop_all', body) :
      post('/api/local-commands/' + action, body),
    write,
    get uncertain() { return Boolean(pending); },
    reset() { pending = undefined; },
  };
}
