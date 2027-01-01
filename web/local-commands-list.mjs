import {runTone, summaryParts} from './sharedassets/command-run.mjs';
import {createListReconciler} from './sharedassets/list-reconciler.mjs';
import {t} from './sharedweb/i18n.mjs';
import {$, node} from './sharedweb/ui.mjs';

// Keep the DOM bounded even for 10,000 commands. The complete summary set
// remains available for search and bulk selection across visual pages.
export function commandList({selection, choose, changed}) {
  const list = /** @type {HTMLElement} */ ($('#registered-commands'));
  const search = /** @type {HTMLInputElement} */ ($('#commands-search'));
  const pager = node('div', null, 'commands-pager');
  const previous = node('button', '‹', 'quiet'), next = node('button', '›', 'quiet');
  const label = node('span');
  previous.type = next.type = 'button';
  pager.hidden = true;
  pager.append(previous, label, next);
  list.after(pager);
  const size = 100;
  let page = 0, rows = [], selected = '', states = {}, locked = false;
  let lastCommands, lastTerm = '', matches = [];

  function create(command) {
    const button = node('button', null, 'registered-command');
    button.type = 'button';
    const title = node('strong');
    title.append(node('span', null, 'run-dot'), node('span'));
    button.append(title, node('span'));
    button.addEventListener('click', () => choose(command.id));
    const row = node('div', null, 'registered-command-row');
    row.append(selection.checkbox(command), button);
    return row;
  }
  function update(row, command) {
    const [check, button] = row.children;
    const [title, description] = button.children;
    const [dot, name] = title.children;
    check.setAttribute('aria-label', t('web.commands.select_command', {name: command.name}));
    button.setAttribute('aria-pressed', String(command.id === selected));
    button.disabled = locked;
    const run = states[command.id];
    const summary = summaryParts(run, t).join(' · ');
    dot.dataset.state = runTone(run);
    dot.hidden = !dot.dataset.state;
    dot.title = summary;
    dot.setAttribute('aria-label', summary);
    if (name.textContent !== command.name) name.textContent = command.name;
    const detail = command.description || (command.aliases ?? []).join(' / ');
    if (description.textContent !== detail) description.textContent = detail;
  }
  const reconcile = createListReconciler(list, {key: item => item.id, create, update});
  const empty = node('p');

  function paint(commands, id, runs, busy, locate = false) {
    selected = id; states = runs; locked = busy;
    const term = search.value.trim().toLocaleLowerCase('en-US');
    if (commands !== lastCommands || term !== lastTerm) {
      matches = commands.filter(command => !term || [command.name, ...(command.aliases ?? [])]
        .some(name => name.toLocaleLowerCase('en-US').includes(term)));
      matches.sort((a, b) => a.name.localeCompare(b.name, 'en-US'));
      if (lastTerm !== term) page = 0;
      lastCommands = commands; lastTerm = term;
      selection.sync(commands);
    }
    const total = Math.ceil(matches.length / size);
    if (locate) page = Math.floor(matches.findIndex(item => item.id === selected) / size);
    page = Math.max(0, Math.min(page, total - 1));
    rows = matches.slice(page * size, (page + 1) * size);
    pager.hidden = total <= 1;
    previous.disabled = busy || !page;
    next.disabled = busy || page + 1 >= total;
    label.textContent = t('web.commands.page', {page: page + 1, total});
    previous.setAttribute('aria-label', t('web.commands.previous'));
    next.setAttribute('aria-label', t('web.commands.next'));
    if (rows.length) empty.remove();
    reconcile(rows);
    if (!rows.length) {
      empty.textContent = t(commands.length ? 'web.commands.empty_no_match' : 'web.commands.empty_none');
      if (!empty.parentElement) list.append(empty);
    }
    selection.paint();
    if (locate && id) list.querySelector?.('[aria-pressed="true"]')?.scrollIntoView?.({block: 'nearest'});
  }

  function move(delta) {
    if (locked) return;
    page += delta;
    list.scrollTop = 0;
    changed();
  }
  previous.onclick = () => move(-1);
  next.onclick = () => move(1);
  return {paint, ids: () => [...new Set([selected, ...rows.map(item => item.id)].filter(Boolean))]};
}
