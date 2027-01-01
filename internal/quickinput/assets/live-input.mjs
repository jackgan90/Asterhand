import {liveEditors} from '../../../web/sharedassets/live-editors.mjs';

export function connectLiveInput(bridge, editor, chat) {
  const live = liveEditors();
  const slot = live.register({
    target: () => ({
      kind: 'chat', node_id: live.nodeID, role_id: chat.liveTarget().role_id || 'default',
      conversation_id: chat.liveTarget().conversation_id
    }),
    targetVersion: () => chat.liveTarget().selection,
    // A human joining a shared chat doesn't open its editor to automation.
    busy() {
      const target = chat.liveTarget();
      return target.remote || target.restricted || target.imagesBusy || !editor.liveState();
    },
    version: () => [editor.liveState()?.revision, chat.liveTarget().imageRevision],
    read: () => ({text: editor.liveState().text, mode: 'message'}),
    apply(value) {
      if (value.mode && value.mode !== 'message') {
        throw Object.assign(new Error('invalid_parameters'), {code:'invalid_parameters'});
      }
      editor.replaceLive(value.text);
    },
    commit: (id, snapshot) => chat.submitLive(id, snapshot.target.conversation_id)
  });
  const unsubscribe = bridge.subscribe(message => {
    if (message.kind === 'init') {
      slot.invalidate();
      live.attach();
    }
    if (message.kind === 'editor_request') {
      void live.receive(message, ({reply}) => editor.post('editor_reply', {editor_reply:reply}));
    }
  });
  window.addEventListener('pagehide', () => {
    live.stop();
    unsubscribe();
  }, {once:true});
}
