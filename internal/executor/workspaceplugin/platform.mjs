import {platformTools, platformToolSpec, normalizePlatformArgs} from './platform-normalize.mjs';
import {toolDisplaySpecs} from './tool-display.mjs';

export function createPlatformTools(client, coordinator) {
  return platformTools.map(name => ({
    name,
    label: name.replaceAll('_', ' '),
    ...platformToolSpec(name),
    display: toolDisplaySpecs[name],
    execute: (toolCallId, params, signal) => coordinator.runTool(name, toolCallId, params, signal, async ctx => {
      const {action, digest, longTimeout} = normalizePlatformArgs(name, params);
      const result = await ctx.tracker.track(client.request('platform/call', {
        id: ctx.id,
        run: ctx.run,
        conversation: ctx.conversation,
        tool: name,
        platform_action: action,
        platform_digest: digest,
        platform_args: params,
      }, longTimeout ? 35000 : 25000, ctx.signal));
      return {content: [{type: 'text', text: JSON.stringify(result)}], platformCommitted: true};
    }),
  }));
}
