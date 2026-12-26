import {createHash} from 'node:crypto';
import {readFileSync} from 'node:fs';

const {tools, fields} = JSON.parse(readFileSync(new URL('./platform-schema.json', import.meta.url), 'utf8'));
const {platform: platformRules} = JSON.parse(readFileSync(new URL('./normalize-rules.json', import.meta.url), 'utf8'));
export const platformTools = Object.freeze(Object.keys(tools));
const has = (value, key) => Object.hasOwn(value, key);
const object = value => value !== null && typeof value === 'object' && !Array.isArray(value);
const split = text => text ? text.split(' ') : [];
const invalid = message => Object.assign(new Error(message), {code: 'invalid_request'});
const names = values => values.length ? values.join(', ') : 'none';
const parameterNames = (spec, actionSpec, key) => [...split(spec[key]), ...split(actionSpec?.[key])];
const roleIDPattern = new RegExp(platformRules.roleIdPattern);
const maxObjectKeyBytes = platformRules.maxObjectKeyBytes;

const actionDefaults = {
  local_command_run_status: [
    {action: 'list', when: a => !a.run_id, condition: 'when run_id is missing or empty'},
    {action: 'wait', when: a => typeof a.wait_seconds === 'number' && a.wait_seconds >= 1, condition: 'when run_id is provided and wait_seconds is at least 1'},
    {action: 'status'},
  ],
  coding_worker_send: [{action: 'send'}],
  coding_worker_wait: [{action: 'wait'}],
};

export function defaultPlatformAction(tool, a) {
  return has(actionDefaults, tool) ? actionDefaults[tool].find(rule => !rule.when || rule.when(a)).action : '';
}

function toolField(tool, name) {
  if (name === 'action') return {type: 'string', enum: Object.keys(tools[tool].actions)};
  const overrides = tools[tool].fieldOverrides;
  return overrides && has(overrides, name) ? overrides[name] : fields[name];
}

function fieldValid(field, value) {
  switch (field?.type) {
    case 'string': return typeof value === 'string' && value.isWellFormed() &&
      (!field.maxLength || Buffer.byteLength(value) <= field.maxLength) && (!field.enum || field.enum.includes(value));
    case 'boolean': return typeof value === 'boolean';
    case 'integer': return Number.isSafeInteger(value) && value >= field.minimum && value <= field.maximum;
    case 'array': return Array.isArray(value) && value.length <= field.maxItems && value.every(v => fieldValid(field.items, v));
    case 'object': {
      if (!object(value)) return false;
      const entries = Object.entries(value);
      return entries.length > 0 && entries.length <= field.maxProperties && entries.every(([key, entry]) =>
        key.length > 0 && key.isWellFormed() && Buffer.byteLength(key) <= maxObjectKeyBytes && fieldValid(field.additionalProperties, entry));
    }
    default: return false;
  }
}

function fieldConstraint(field) {
  switch (field.type) {
    case 'string': {
      const expected = field.enum ? 'one of ' + field.enum.map(value => JSON.stringify(value)).join(', ') : 'a well-formed string';
      return field.maxLength ? expected + ' of at most ' + field.maxLength + ' UTF-8 bytes' : expected;
    }
    case 'boolean': return 'a boolean (true or false)';
    case 'integer': return 'an integer between ' + field.minimum + ' and ' + field.maximum;
    case 'array': return 'an array of at most ' + field.maxItems + ' items, each ' + fieldConstraint(field.items);
    case 'object': return 'an object with 1 to ' + field.maxProperties +
      ' non-empty keys of at most ' + maxObjectKeyBytes + ' UTF-8 bytes and values each matching ' + fieldConstraint(field.additionalProperties);
  }
}

function normalizeOptions(tool, action, a) {
  const rule = tools[tool].actions?.[action]?.rule;
  const condDefaults = platformRules.conditionalDefaults;
  switch (tool) {
    case 'local_commands_list':
      a.query = (a.query ?? '').trim().replace(/^\/+/, '');
      break;
    case 'local_command_run_status':
      if (has(a, 'encoding')) {
        const encoding = a.encoding.trim().toLowerCase();
        if (!has(platformRules.encodingAliases, encoding)) {
          throw invalid('Unsupported encoding. Use auto, utf-8, gbk, big5, or utf-16le.');
        }
        a.encoding = platformRules.encodingAliases[encoding];
      }
      if (action === 'status' && (a.wait_seconds ?? 0) !== 0 || action === 'wait' && a.wait_seconds === 0) {
        throw invalid('local_command_run_status action "' + action + '". ' + rule);
      }
      break;
    case 'coding_harnesses_list':
      if (a.include_models) {
        if (!a.harness_id) throw invalid('Provide harness_id when include_models=true.');
        a.models_limit ??= condDefaults.coding_harnesses_list.models_limit;
        a.refresh_models ??= condDefaults.coding_harnesses_list.refresh_models;
      } else {
        const modelOptions = ['models_cursor', 'models_limit', 'refresh_models'].filter(k => has(a, k));
        if (modelOptions.length) throw invalid('Set include_models=true and provide harness_id to use ' + names(modelOptions) + '.');
      }
      break;
    case 'coding_workers_list':
      if (has(a, 'worker_id')) {
        if (!a.worker_id.trim()) throw invalid('Provide a non-blank worker_id or omit it to list workers.');
        const listOptions = ['workspace_root', 'include_closed', 'limit', 'cursor'].filter(k => has(a, k));
        if (listOptions.length) throw invalid('Remove ' + names(listOptions) + ' when retrieving a single worker by worker_id.');
      } else {
        a.limit ??= condDefaults.coding_workers_list.limit;
        a.include_closed ??= condDefaults.coding_workers_list.include_closed;
      }
      break;
    case 'coding_worker_create':
      if (!/^(?:\/(?![\\/])|[A-Za-z]:[\\/])/.test(a.workspace_root) || a.workspace_root.includes('\0')) {
        throw invalid('workspace_root must be a local absolute path, such as /workspace/project or C:/workspace/project, without NUL characters.');
      }
      if (a.access_mode !== 'workspace_write') {
        if (a.approval_mode === 'ask_human') throw invalid('approval_mode=ask_human requires access_mode=workspace_write.');
        a.approval_mode = condDefaults.coding_worker_create.nonWorkspaceWriteApprovalMode;
      }
      break;
    case 'coding_worker_send':
      if (a.artifact_paths?.some(path => /^[\s\u0085]*[\\/]{2}/.test(path))) {
        throw invalid('Use local artifact_paths in the worker workspace. UNC and Windows device paths are disallowed.');
      }
      if (action === 'reply') {
        const choices = platformRules.replyChoices.filter(k => has(a, k));
        if (choices.length !== 1 || choices[0] === 'escalate_to_human' && !a.escalate_to_human ||
          choices[0] === 'text' && !a.text.trim()) throw invalid(rule);
      }
      break;
    case 'coding_worker_wait':
      if (action === 'wait' && a.wait_seconds === 0 || has(a, 'after_seq') && has(a, 'before_seq')) throw invalid(rule);
      break;
    case 'node_chat_send':
      if (has(a, 'role_id') && a.role_id !== platformRules.roleIdDefault && !roleIDPattern.test(a.role_id)) {
        throw invalid('Parameter "role_id" for node_chat_send must be "default" or a role ID like "r_<16 hex>".');
      }
      break;
  }
}

// Match Go json.Marshal, including UTF-8 key order and its HTML/line-separator escapes.
function canonicalJSON(value) {
  if (Array.isArray(value)) return '[' + value.map(canonicalJSON).join(',') + ']';
  if (object(value)) {
    const keys = Object.keys(value).sort((a, b) => Buffer.compare(Buffer.from(a), Buffer.from(b)));
    return '{' + keys.map(k => canonicalJSON(k) + ':' + canonicalJSON(value[k])).join(',') + '}';
  }
  return JSON.stringify(value).replace(/[<>&\u2028\u2029]/g, c => '\\u' + c.charCodeAt(0).toString(16).padStart(4, '0'));
}

export function normalizePlatformArgs(tool, raw) {
  const spec = typeof tool === 'string' && has(tools, tool) ? tools[tool] : undefined;
  if (!spec) throw invalid('Unknown platform tool. Choose one of ' + names(platformTools) + '.');
  if (!object(raw)) throw invalid('Pass a JSON object as parameters for ' + tool + '.');
  const args = {...raw};
  const action = has(args, 'action') ? args.action : defaultPlatformAction(tool, args);
  const actionSpec = spec.actions && typeof action === 'string' && has(spec.actions, action) ? spec.actions[action] : null;
  if (spec.actions && !actionSpec) {
    throw invalid('Invalid action for ' + tool + '. Choose one of ' + names(Object.keys(spec.actions)) + '.');
  }
  const context = actionSpec ? tool + ' action "' + action + '"' : tool;
  const allowed = parameterNames(spec, actionSpec, 'fields');
  for (const [key, value] of Object.entries(args)) {
    if (!allowed.includes(key)) {
      throw invalid('Parameter "' + key + '" is not accepted by ' + context + '. Allowed parameters are ' + names(allowed) + '.');
    }
    const field = toolField(tool, key);
    if (!fieldValid(field, value)) {
      throw invalid('Parameter "' + key + '" for ' + context + ' must be ' + fieldConstraint(field) + '.');
    }
  }
  const required = parameterNames(spec, actionSpec, 'required');
  for (const key of required) {
    if (!has(args, key) || typeof args[key] === 'string' && !args[key].trim()) {
      throw invalid('Provide a non-blank "' + key + '" for ' + context + '. Required parameters are ' + names(required) + '.');
    }
  }
  normalizeOptions(tool, action, args);
  const normalized = {...spec.defaults, ...actionSpec?.defaults, ...args, ...(action ? {action} : {})};
  const digest = createHash('sha256').update(canonicalJSON([tool, normalized])).digest('hex');
  return {action, digest, longTimeout: action === 'wait' || tool === 'coding_harnesses_list' && normalized.include_models};
}

function toolDescription(tool, spec) {
  if (!spec.actions) return spec.description;
  const defaults = actionDefaults[tool];
  const choices = defaults.map(({action, condition}) =>
    '"' + action + '"' + (condition ? ' ' + condition : defaults.length > 1 ? ' otherwise' : ''));
  const note = 'Set action explicitly to choose a branch other than the default. When omitted, action defaults to ' + names(choices) + '.';
  const actions = Object.entries(spec.actions).map(([action, actionSpec]) => {
    const required = parameterNames(spec, actionSpec, 'required');
    const optional = parameterNames(spec, actionSpec, 'fields').filter(key => key !== 'action' && !required.includes(key));
    const requiredText = required.length ? 'Required parameters are ' + names(required) + '.' : 'No required parameters.';
    const optionalText = optional.length ? 'Optional parameters are ' + names(optional) + '.' : 'No optional parameters.';
    const summary = '- action="' + action + '". ' + requiredText + ' ' + optionalText;
    return actionSpec.rule ? summary + ' ' + actionSpec.rule : summary;
  });
  return [spec.description, note, 'Parameters by action', ...actions].join('\n');
}

export function platformToolSpec(tool) {
  const spec = tools[tool];
  const allFields = new Set([...split(spec.fields), ...Object.values(spec.actions ?? {}).flatMap(item => split(item.fields))]);
  return {
    description: toolDescription(tool, spec),
    parameters: {
      type: 'object',
      properties: Object.fromEntries([...allFields].map(key => [key, toolField(tool, key)])),
      required: split(spec.required),
      additionalProperties: false,
    },
  };
}
