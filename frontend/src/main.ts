import './style.css'
import { Events } from '@wailsio/runtime'
import * as API from '../bindings/github.com/dk253/pipewrench/internal/ui/service.js'
import type {
  Connection,
  Folder,
  Settings,
} from '../bindings/github.com/dk253/pipewrench/internal/config/models.js'
import type {
  FilePreview,
  ImportPreview,
  Snapshot,
  TunnelView,
} from '../bindings/github.com/dk253/pipewrench/internal/manager/models.js'
import type { UpdateStatus } from '../bindings/github.com/dk253/pipewrench/internal/ui/models.js'
import type { Host } from '../bindings/github.com/dk253/pipewrench/internal/importer/sshconfig/models.js'
import type { Profile as AWSProfile } from '../bindings/github.com/dk253/pipewrench/internal/awsx/models.js'
import { icons, stateGlyph, type State } from './icons'

// ---------------------------------------------------------------- helpers

type Attrs = Record<string, unknown>
type Child = Node | string | null | undefined | false

function h<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  attrs: Attrs = {},
  ...kids: Child[]
): HTMLElementTagNameMap[K] {
  const el = document.createElement(tag)
  for (const [k, v] of Object.entries(attrs)) {
    if (v === undefined || v === null || v === false) continue
    if (k === 'class') el.className = String(v)
    else if (k === 'html') el.innerHTML = String(v)
    else if (k.startsWith('on') && typeof v === 'function')
      el.addEventListener(k.slice(2), v as EventListener)
    else if (k === 'value') (el as HTMLInputElement).value = String(v)
    else if (k === 'checked') (el as HTMLInputElement).checked = Boolean(v)
    else if (v === true) el.setAttribute(k, '')
    else el.setAttribute(k, String(v))
  }
  for (const c of kids) if (c !== null && c !== undefined && c !== false) el.append(c)
  return el
}
const icon = (svg: string) => h('span', { html: svg, style: 'display:contents' })
const $ = (sel: string) => document.querySelector(sel) as HTMLElement

function ago(iso: string | Date | undefined): string {
  if (!iso) return ''
  const t = typeof iso === 'string' ? Date.parse(iso) : iso.getTime()
  if (!t || t < 0) return ''
  const s = Math.max(0, Math.round((Date.now() - t) / 1000))
  if (s < 60) return 'a moment'
  const m = Math.round(s / 60)
  if (m < 60) return `${m} min`
  const hr = Math.round(m / 60)
  if (hr < 48) return `${hr} h`
  return `${Math.round(hr / 24)} days`
}
function secondsUntil(iso?: string | null): number {
  if (!iso) return 0
  return Math.max(0, Math.round((Date.parse(iso) - Date.now()) / 1000))
}
function errMsg(e: unknown): string {
  const m =
    e && typeof e === 'object' && 'message' in e
      ? String((e as { message: unknown }).message)
      : String(e)
  return m.charAt(0).toUpperCase() + m.slice(1)
}

const PRESETS: [number, string][] = [
  [3306, 'MySQL'],
  [5432, 'Postgres'],
  [27017, 'MongoDB'],
  [6379, 'Redis'],
  [5672, 'RabbitMQ'],
  [15672, 'RabbitMQ admin'],
  [9200, 'Elasticsearch'],
  [3000, 'Grafana / web app'],
  [8080, 'HTTP 8080'],
  [80, 'HTTP'],
  [443, 'HTTPS'],
]
const presetName = (p: number) => PRESETS.find(([n]) => n === p)?.[1]

// ---------------------------------------------------------------- state

type SheetKind = null | 'settings' | 'import' | 'export' | 'about'
const S = {
  snap: null as Snapshot | null,
  selected: null as string | null,
  isNew: false,
  draft: null as Connection | null,
  dirty: false,
  nameTouched: false,
  errors: {} as Record<string, string>,
  filter: '',
  sheet: null as SheetKind,
  importSource: 'securepipes' as 'securepipes' | 'sshconfig' | 'file',
  filePreview: null as FilePreview | null,
  fileUser: '',
  fileProfiles: {} as Record<string, string>,
  exportChecked: new Set<string>(),
  exportUsers: true,
  importPreview: null as ImportPreview | null,
  importChecked: new Set<string>(),
  importPrivate: false,
  toast: null as null | { text: string; action?: { label: string; run: () => void } },
  toastTimer: 0 as number | undefined,
  hosts: [] as Host[],
  confirmChange: false,
  showFp: false,
  fixError: '',
  spRunning: false,
  claude: null as null | { claudeOnPath: boolean; command: string; desktopConfig: string },
  update: null as null | UpdateStatus,
  claudeResult: '',
  // Folder being named inline: an existing folder's ID, or 'new'. While set,
  // the list doesn't re-render, so typing isn't interrupted.
  editingFolder: null as string | null,
  // Tunnels to file under the folder being created (from "New Folder…").
  pendingMove: [] as string[],
  // New Tunnel started from a folder's menu lands in that folder.
  newFolderId: '',
}

const LS_LAN_DISMISSED = 'pw.lanBannerDismissed'
const LS_COLLAPSED = 'pw.collapsedFolders'
// Collapsed folders are a view preference, so they live here, not in config.
const collapsed = new Set<string>(
  (() => {
    try {
      return JSON.parse(localStorage.getItem(LS_COLLAPSED) || '[]') as string[]
    } catch {
      return []
    }
  })(),
)
function setCollapsed(id: string, on: boolean) {
  if (on) collapsed.add(id)
  else collapsed.delete(id)
  localStorage.setItem(LS_COLLAPSED, JSON.stringify([...collapsed]))
}
let awsProfiles: AWSProfile[] = []
let awsSignIn: null | { profile: string; code: string } = null

function tunnels(): TunnelView[] {
  return S.snap?.tunnels ?? []
}
function folders(): Folder[] {
  return S.snap?.folders ?? []
}
function folderName(id: string | undefined): string {
  return (id && folders().find((f) => f.id === id)?.name) || ''
}
function current(): TunnelView | undefined {
  return tunnels().find((t) => t.config.id === S.selected)
}
function effState(v: TunnelView): State {
  return (v.on ? v.status.state : 'off') as State
}

// ---------------------------------------------------------------- data

async function refresh() {
  S.snap = await API.Snapshot()
  const v = current()
  if (v && S.draft && !S.dirty && !S.isNew) {
    S.draft.folderId = v.config.folderId
    S.draft.revision = v.config.revision
  }
  if (S.selected && !current() && !S.isNew) S.selected = null
  if (!S.selected && !S.isNew && tunnels().length) select(tunnels()[0].config.id, false)
  render()
}

// reveal opens the folder holding a tunnel, e.g. when it's chosen from the tray.
function reveal(id: string) {
  const f = tunnels().find((t) => t.config.id === id)?.config.folderId
  if (f && collapsed.has(f)) setCollapsed(f, false)
}

function select(id: string | null, doRender = true) {
  if (S.dirty && S.selected !== id && !confirmDiscard()) return
  S.selected = id
  S.isNew = false
  const v = current()
  S.draft = v ? (structuredClone(v.config) as Connection) : null
  S.dirty = false
  S.errors = {}
  S.confirmChange = false
  S.showFp = false
  S.fixError = ''
  if (doRender) render(true)
}

function confirmDiscard(): boolean {
  // Edits are cheap to redo; keep this a quiet, explicit choice.
  return window.confirm('Discard your unsaved changes?')
}

async function startNew(prefill?: Partial<Connection>) {
  const folderId = S.newFolderId
  S.newFolderId = ''
  if (S.dirty && !confirmDiscard()) return
  const c = await API.NewTunnel()
  c.folderId = folderId
  Object.assign(c, prefill ?? {})
  S.isNew = true
  S.selected = null
  S.draft = c
  S.dirty = Boolean(prefill)
  S.nameTouched = Boolean(prefill?.name)
  S.errors = {}
  render(true)
  setTimeout(() => (document.querySelector('.paste textarea') as HTMLElement | null)?.focus(), 30)
}

function showToast(text: string, action?: { label: string; run: () => void }) {
  S.toast = { text, action }
  window.clearTimeout(S.toastTimer)
  S.toastTimer = window.setTimeout(() => {
    S.toast = null
    renderToast()
  }, 10000)
  renderToast()
}

// ---------------------------------------------------------------- render

let formKey = ''

function render(forceForm = false) {
  const root = $('#app')
  if (!root.dataset.built) buildSkeleton(root)
  document.body.classList.toggle('os-windows', S.snap?.os === 'windows')
  renderList()
  renderDetail(forceForm)
  renderSheet()
  renderToast()
}

function buildSkeleton(root: HTMLElement) {
  root.dataset.built = '1'
  root.replaceChildren(
    h(
      'aside',
      { class: 'sidebar' },
      h(
        'div',
        { class: 'titlebar' },
        h('h1', {}, 'PipeWrench'),
        h(
          'button',
          {
            class: 'quiet icon-btn',
            onclick: () => startNewFolder(),
            title: 'New folder (⇧⌘N)',
            'aria-label': 'New folder',
          },
          icon(icons.folderPlus),
        ),
        h(
          'button',
          {
            class: 'quiet icon-btn',
            title: 'Settings (⌘,)',
            'aria-label': 'Settings',
            onclick: () => openSheet('settings'),
          },
          icon(icons.gear),
        ),
      ),
      h('div', { id: 'filter-slot' }),
      h('div', {
        class: 'list',
        id: 'list',
        tabindex: '0',
        role: 'listbox',
        'aria-label': 'Tunnels',
        onkeydown: listKeys,
        oncontextmenu: (e: MouseEvent) => {
          // Empty space in the list: offer a new folder.
          if ((e.target as HTMLElement).closest('.row, .group-head, .folder-head')) return
          e.preventDefault()
          openMenu(e, [{ label: 'New Folder', run: () => startNewFolder() }])
        },
      }),
      h(
        'div',
        { class: 'sidebar-foot' },
        h(
          'button',
          { onclick: () => startNew(), title: 'New tunnel (⌘N)' },
          icon(icons.plus),
          'New Tunnel',
        ),

        h(
          'button',
          {
            class: 'quiet small',
            onclick: () => openExport(),
            title: 'Share tunnels with a colleague',
          },
          'Share…',
        ),
        h('span', { class: 'spacer' }),
        h(
          'button',
          { class: 'quiet small', id: 'all-off', onclick: () => API.TurnAllOff() },
          'Turn All Off',
        ),
      ),
    ),
    h('main', { class: 'detail', id: 'detail' }),
  )
}

function groups(list: TunnelView[]) {
  const map = new Map<string, { label: string; items: TunnelView[]; aws: boolean }>()
  for (const v of list) {
    const aws = v.config.transport === 'ssm'
    const key = (aws ? 'aws|' : '') + v.server.toLowerCase()
    if (!map.has(key)) map.set(key, { label: v.server, items: [], aws })
    map.get(key)!.items.push(v)
  }
  return [...map.values()].sort((a, b) => a.label.localeCompare(b.label))
}

function renderList(force = false) {
  // Don't rebuild under the user's fingers while they name a folder.
  if (S.editingFolder && !force && document.querySelector('.folder-name-input')) return
  const all = tunnels()
  const slot = $('#filter-slot')
  if (all.length > 8) {
    if (!slot.firstChild) {
      slot.append(
        h(
          'div',
          { class: 'filter' },
          icon(icons.search),
          h('input', {
            type: 'text',
            id: 'filter',
            placeholder: 'Filter',
            'aria-label': 'Filter tunnels',
            value: S.filter,
            oninput: (e: Event) => {
              S.filter = (e.target as HTMLInputElement).value
              renderList()
            },
            onkeydown: (e: KeyboardEvent) => {
              if (e.key === 'Escape') {
                S.filter = ''
                ;(e.target as HTMLInputElement).value = ''
                renderList()
                $('#list').focus()
              }
              if (e.key === 'ArrowDown') $('#list').focus()
            },
          }),
        ),
      )
    }
  } else slot.replaceChildren()

  const q = S.filter.trim().toLowerCase()
  const matches = (v: TunnelView) =>
    `${v.config.name} ${v.server} ${v.config.localPort} ${v.config.remotePort} ${v.folder ?? ''}`
      .toLowerCase()
      .includes(q)
  const shown = q ? all.filter(matches) : all

  const list = $('#list')
  const kids: Node[] = []
  if (S.editingFolder === 'new') kids.push(folderSection(null, []))
  for (const f of folders()) {
    const items = shown.filter((v) => v.config.folderId === f.id)
    if (q && !items.length) continue
    kids.push(folderSection(f, items, Boolean(q)))
  }
  const loose = shown.filter((v) => !folderName(v.config.folderId))
  // The unfiled area is also where you drop a tunnel to take it out of a folder.
  kids.push(
    dropZone(
      h(
        'div',
        { class: `loose ${folders().length ? 'has-folders' : ''}` },
        folders().length
          ? h('div', { class: 'drop-hint' }, 'Drop here to take it out of the folder')
          : null,
        ...serverGroups(loose),
      ),
      '',
    ),
  )
  if (!all.length && !folders().length) {
    kids.push(h('div', { class: 'muted small', style: 'padding:12px 8px' }, 'No tunnels yet.'))
  } else if (q && !shown.length) {
    kids.push(
      h(
        'div',
        { class: 'muted small', style: 'padding:12px 8px' },
        `Nothing matches “${S.filter}”.`,
      ),
    )
  }
  if (S.isNew) {
    kids.unshift(
      h(
        'div',
        { class: 'group' },
        h(
          'div',
          { class: 'row selected', 'aria-selected': 'true' },
          icon(stateGlyph('off')),
          h('span', { class: 'name' }, S.draft?.name || 'New Tunnel'),
        ),
      ),
    )
  }
  list.replaceChildren(...kids)
  const input = list.querySelector<HTMLInputElement>('.folder-name-input')
  if (input && document.activeElement !== input) {
    input.focus()
    input.select()
  }
  const anyOn = all.some((v) => v.on)
  ;($('#all-off') as HTMLButtonElement).style.visibility = anyOn ? 'visible' : 'hidden'
}

// Worst state first, so a collapsed folder never hides a problem.
const SEVERITY: State[] = [
  'problem',
  'needsYou',
  'reconnecting',
  'degraded',
  'connecting',
  'connected',
]

function folderSummary(items: TunnelView[]): State | null {
  const states = items.filter((v) => v.on).map(effState)
  return SEVERITY.find((s) => states.includes(s)) ?? null
}

function folderSection(f: Folder | null, items: TunnelView[], filtering = false): HTMLElement {
  const id = f?.id ?? 'new'
  const editing = S.editingFolder === id
  const open = filtering || !f || !collapsed.has(f.id)
  const summary = open ? null : folderSummary(items)
  const onCount = items.filter((v) => v.on).length
  const toggle = () => {
    if (!f || editing) return
    setCollapsed(f.id, open)
    renderList()
  }
  const head = h(
    'div',
    {
      class: 'folder-head',
      role: 'button',
      tabindex: editing ? undefined : '0',
      'aria-expanded': String(open),
      'aria-label': f
        ? `${f.name}, ${items.length} tunnel${items.length === 1 ? '' : 's'}`
        : 'New folder',
      title: !open && onCount ? `${onCount} on` : undefined,
      onclick: toggle,
      ondblclick: (e: MouseEvent) => {
        if (!f || editing) return
        e.preventDefault()
        // The two clicks toggled it twice; leave it as it was and rename.
        startRenameFolder(f.id)
      },
      onkeydown: (e: KeyboardEvent) => {
        if (editing || !f) return
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          toggle()
        } else if (e.key === 'ArrowLeft' && open) toggle()
        else if (e.key === 'ArrowRight' && !open) toggle()
      },
      oncontextmenu: (e: MouseEvent) => {
        if (!f) return
        e.preventDefault()
        folderMenu(e, f, items)
      },
    },
    h('span', { class: `chev-wrap ${open ? 'open' : ''}`, html: icons.chevron }),
    icon(icons.folder),
    editing ? folderNameInput(f) : h('span', { class: 'label', title: f!.name }, f!.name),
    summary ? icon(stateGlyph(summary, 10)) : null,
    f ? h('span', { class: 'count' }, String(items.length)) : null,
  )
  const body = open
    ? h(
        'div',
        { class: 'folder-body' },
        ...(items.length
          ? serverGroups(items)
          : f
            ? [h('div', { class: 'folder-empty' }, 'Drag tunnels here')]
            : []),
      )
    : null
  const el = h(
    'div',
    { class: 'folder', role: 'group', 'aria-label': f?.name ?? 'New folder' },
    head,
    body,
  )
  return f ? dropZone(el, f.id) : el
}

function folderNameInput(f: Folder | null) {
  let done = false
  const input = h('input', {
    type: 'text',
    class: 'folder-name-input',
    value: f?.name ?? '',
    placeholder: 'Folder name',
    'aria-label': 'Folder name',
    maxlength: '60',
    spellcheck: 'false',
    onclick: (e: Event) => e.stopPropagation(),
    ondblclick: (e: Event) => e.stopPropagation(),
    onkeydown: (e: KeyboardEvent) => {
      e.stopPropagation()
      if (e.key === 'Enter') {
        e.preventDefault()
        commit()
      } else if (e.key === 'Escape') {
        e.preventDefault()
        cancel()
      }
    },
    // Clicking away with a bad name gives up rather than trapping focus.
    onblur: () => commit(true),
  }) as HTMLInputElement
  const cancel = () => {
    if (done) return
    done = true
    S.editingFolder = null
    S.pendingMove = []
    renderList(true)
    $('#list').focus()
  }
  const commit = async (cancelOnError = false) => {
    if (done) return
    const name = input.value.trim()
    if (!name || (f && name === f.name)) return cancel()
    done = true
    try {
      if (f) {
        await API.RenameFolder(f.id, name)
      } else {
        const created = await API.CreateFolder(name)
        if (S.pendingMove.length) {
          await API.MoveToFolder(S.pendingMove, created.id)
          if (S.draft && S.pendingMove.includes(S.draft.id)) S.draft.folderId = created.id
        }
      }
      S.editingFolder = null
      S.pendingMove = []
      await refresh()
      $('#list').focus()
    } catch (e) {
      showToast(errMsg(e))
      done = false
      if (cancelOnError) return cancel()
      // Keep the field so they can fix the name.
      setTimeout(() => input.focus(), 0)
    }
  }
  return input
}

function startNewFolder(moveIds: string[] = []) {
  closeMenu()
  S.editingFolder = 'new'
  S.pendingMove = moveIds
  renderList(true)
  $('#list').scrollTop = 0
}

function startRenameFolder(id: string) {
  closeMenu()
  if (collapsed.has(id)) setCollapsed(id, false)
  S.editingFolder = id
  renderList(true)
}

async function deleteFolder(f: Folder) {
  try {
    const ids = (await API.DeleteFolder(f.id)) ?? []
    setCollapsed(f.id, false)
    await refresh()
    const n = ids.length
    showToast(
      n
        ? `Deleted folder “${f.name}”. Its ${n === 1 ? 'tunnel is' : `${n} tunnels are`} still here.`
        : `Deleted folder “${f.name}”`,
      {
        label: 'Undo',
        run: async () => {
          try {
            const again = await API.CreateFolder(f.name)
            if (ids.length) await API.MoveToFolder(ids, again.id)
          } catch (e) {
            showToast(errMsg(e))
          }
          await refresh()
        },
      },
    )
  } catch (e) {
    showToast(errMsg(e))
  }
}

async function moveTo(ids: string[], folderId: string) {
  if (!ids.length) return
  try {
    await API.MoveToFolder(ids, folderId)
    if (S.draft && ids.includes(S.draft.id)) S.draft.folderId = folderId
    if (folderId && collapsed.has(folderId)) setCollapsed(folderId, false)
    await refresh()
  } catch (e) {
    showToast(errMsg(e))
  }
}

// Menu entries that file tunnels under a folder.
function moveItems(ids: string[], currentFolder: string | null): MenuItem[] {
  const out: MenuItem[] = [{ label: 'Move to', header: true }]
  for (const f of folders())
    out.push({ label: f.name, checked: currentFolder === f.id, run: () => moveTo(ids, f.id) })
  if (folders().length)
    out.push({ label: 'No Folder', checked: currentFolder === '', run: () => moveTo(ids, '') })
  out.push({ label: 'New Folder…', run: () => startNewFolder(ids) })
  return out
}

function folderMenu(e: MouseEvent, f: Folder, items: TunnelView[]) {
  openMenu(e, [
    { label: 'Rename', run: () => startRenameFolder(f.id) },
    {
      label: 'New Tunnel in This Folder',
      run: () => {
        S.newFolderId = f.id
        startNew()
      },
    },
    items.some((v) => v.on)
      ? {
          label: 'Turn All Off in Folder',
          run: () => items.forEach((v) => v.on && API.SetOn(v.config.id, false)),
        }
      : null,
    { sep: true },
    { label: 'Delete Folder', danger: true, run: () => deleteFolder(f) },
  ])
}

function rowMenu(e: MouseEvent, v: TunnelView) {
  openMenu(e, [
    { label: v.on ? 'Turn Off' : 'Turn On', run: () => API.SetOn(v.config.id, !v.on) },
    { label: 'Copy Address', run: () => copyAddr(v) },
    { sep: true },
    ...moveItems([v.config.id], folderName(v.config.folderId) ? v.config.folderId! : ''),
    { sep: true },
    { label: 'Duplicate', run: () => duplicate() },
    { label: 'Delete', danger: true, run: () => deleteSelected() },
  ])
}

// ---------------------------------------------------------------- drag & drop

const DRAG_TYPE = 'application/x-pipewrench-tunnels'

function dragSource(el: HTMLElement, ids: () => string[]) {
  el.draggable = true
  el.addEventListener('dragstart', (e) => {
    if (S.editingFolder) return e.preventDefault()
    e.dataTransfer!.setData(DRAG_TYPE, JSON.stringify(ids()))
    e.dataTransfer!.effectAllowed = 'move'
    // Next tick: changing layout under the pointer in dragstart cancels the
    // drag in WebKit.
    setTimeout(() => document.body.classList.add('dragging'), 0)
  })
  el.addEventListener('dragend', () => {
    document.body.classList.remove('dragging')
    document.querySelectorAll('.drop-over').forEach((n) => n.classList.remove('drop-over'))
  })
  return el
}

function dropZone(el: HTMLElement, folderId: string) {
  const ours = (e: DragEvent) => e.dataTransfer?.types.includes(DRAG_TYPE)
  el.addEventListener('dragover', (e) => {
    if (!ours(e)) return
    e.preventDefault()
    e.stopPropagation()
    e.dataTransfer!.dropEffect = 'move'
    el.classList.add('drop-over')
  })
  el.addEventListener('dragleave', (e) => {
    if (!el.contains(e.relatedTarget as Node)) el.classList.remove('drop-over')
  })
  el.addEventListener('drop', (e) => {
    if (!ours(e)) return
    e.preventDefault()
    e.stopPropagation()
    el.classList.remove('drop-over')
    document.body.classList.remove('dragging')
    const ids = JSON.parse(e.dataTransfer!.getData(DRAG_TYPE) || '[]') as string[]
    moveTo(ids, folderId)
  })
  return el
}

// ---------------------------------------------------------------- context menu

type MenuItem =
  | {
      label: string
      run?: () => void
      checked?: boolean
      danger?: boolean
      header?: boolean
      sep?: never
    }
  | { sep: true; label?: never }

function closeMenu() {
  document.getElementById('ctx-menu')?.remove()
}

function openMenu(e: MouseEvent, items: (MenuItem | null)[]) {
  closeMenu()
  const buttons: HTMLButtonElement[] = []
  const menu = h(
    'div',
    {
      class: 'ctx-menu',
      id: 'ctx-menu',
      role: 'menu',
      onkeydown: (ev: KeyboardEvent) => {
        const i = buttons.indexOf(document.activeElement as HTMLButtonElement)
        if (ev.key === 'Escape') {
          ev.preventDefault()
          closeMenu()
          $('#list').focus()
        } else if (ev.key === 'ArrowDown' || ev.key === 'ArrowUp') {
          ev.preventDefault()
          const d = ev.key === 'ArrowDown' ? 1 : -1
          buttons[(i + d + buttons.length) % buttons.length]?.focus()
        }
      },
    },
    ...items
      .filter((it): it is MenuItem => Boolean(it))
      .map((it) => {
        if (it.sep) return h('div', { class: 'sep', role: 'separator' })
        if (it.header) return h('div', { class: 'hdr' }, it.label)
        const b = h(
          'button',
          {
            role: it.checked === undefined ? 'menuitem' : 'menuitemradio',
            'aria-checked': it.checked === undefined ? undefined : String(it.checked),
            class: `${it.danger ? 'danger' : ''} ${it.checked !== undefined ? 'indent' : ''}`,
            onclick: () => {
              closeMenu()
              it.run?.()
            },
          },
          it.checked ? icon(icons.check) : null,
          it.label,
        ) as HTMLButtonElement
        buttons.push(b)
        return b
      }),
  )
  document.body.append(menu)
  const r = menu.getBoundingClientRect()
  const x = Math.min(e.clientX, window.innerWidth - r.width - 6)
  const y =
    e.clientY + r.height > window.innerHeight - 6 ? Math.max(6, e.clientY - r.height) : e.clientY
  menu.style.left = `${Math.max(6, x)}px`
  menu.style.top = `${y}px`
  buttons[0]?.focus({ preventScroll: true })
}

document.addEventListener('mousedown', (e) => {
  if (!(e.target as HTMLElement).closest('#ctx-menu')) closeMenu()
})
window.addEventListener('blur', closeMenu)
window.addEventListener('resize', closeMenu)

// ---------------------------------------------------------------- server groups

function serverGroups(items: TunnelView[]): Node[] {
  const kids: Node[] = []
  for (const g of groups(items)) {
    // Server status: shared connection (pooling) shows once on the header.
    const on = g.items.filter((v) => v.on)
    let serverState: State = 'off'
    let reason = ''
    let reasonClass = ''
    if (on.length) {
      const s = on[0].status
      serverState = (s.serverState || s.state) as State
      // SSM tunnels each have their own session, so there's no shared
      // server state to summarise on the header (SSM-REVIEW R9).
      const serverLevel = !g.aws && on.every((v) => v.status.message === s.message) && on.length > 1
      if (serverLevel && ['reconnecting', 'needsYou'].includes(s.state)) {
        reason = s.message
      }
      if (serverLevel && s.state === 'problem' && s.problem?.kind === 'hostKeyChanged') {
        reason = s.message
        reasonClass = 'problem'
      }
    }
    const ids = g.items.map((v) => v.config.id)
    const first = g.items[0].config.folderId
    const sameFolder = g.items.every((v) => v.config.folderId === first)
    const head = h(
      'div',
      {
        class: 'group-head',
        title: `Drag to move ${ids.length === 1 ? 'this tunnel' : `all ${ids.length} tunnels`}`,
        oncontextmenu: (e: MouseEvent) => {
          e.preventDefault()
          openMenu(e, moveItems(ids, sameFolder ? (folderName(first) ? first! : '') : null))
        },
      },
      icon(icons.server),
      h('span', { class: 'label', title: g.label }, g.label),
      g.aws ? h('span', { class: 'tag' }, 'AWS') : null,
      on.length && !g.aws ? icon(stateGlyph(serverState, 10)) : null,
    )
    kids.push(
      h(
        'div',
        { class: 'group', role: 'group', 'aria-label': g.label },
        dragSource(head, () => ids),
        reason ? h('div', { class: `group-reason ${reasonClass}` }, reason) : null,
        ...g.items.map((v) => row(v, Boolean(reason))),
      ),
    )
  }
  return kids
}

function row(v: TunnelView, serverExplains: boolean) {
  const st = effState(v)
  const title = v.on && !serverExplains ? v.status.message : v.on ? '' : 'Off'
  const el = h(
    'div',
    {
      class: `row ${v.config.id === S.selected && !S.isNew ? 'selected' : ''}`,
      role: 'option',
      'aria-selected': String(v.config.id === S.selected),
      'data-id': v.config.id,
      title,
      onclick: () => select(v.config.id),
      ondblclick: () => API.Toggle(v.config.id),
      oncontextmenu: (e: MouseEvent) => {
        e.preventDefault()
        if (S.selected !== v.config.id) select(v.config.id)
        // A discarded selection change (unsaved edits) keeps the old tunnel.
        if (S.selected === v.config.id) rowMenu(e, v)
      },
    },
    icon(stateGlyph(st)),
    h('span', { class: 'name' }, v.config.name),
    v.changedByClaude
      ? h('span', { title: 'Changed by Claude', style: 'display:contents', html: icons.sparkle })
      : null,
    v.lanExposed
      ? h('span', {
          title: 'Open to everyone on your network',
          style: 'display:contents',
          html: icons.warn,
        })
      : null,
    h('span', { class: 'port' }, String(v.config.localPort)),
  )
  return dragSource(el, () => [v.config.id])
}

function listKeys(e: KeyboardEvent) {
  if (e.target !== e.currentTarget) return
  const ids = [...document.querySelectorAll<HTMLElement>('.row[data-id]')].map((r) => r.dataset.id!)
  const i = S.selected ? ids.indexOf(S.selected) : -1
  if (e.key === 'ArrowDown' && ids.length) {
    e.preventDefault()
    select(ids[Math.min(ids.length - 1, i + 1)])
  } else if (e.key === 'ArrowUp' && ids.length) {
    e.preventDefault()
    select(ids[Math.max(0, i - 1)])
  } else if (e.key === ' ' && S.selected) {
    e.preventDefault()
    API.Toggle(S.selected)
  } else if ((e.key === 'Backspace' || e.key === 'Delete') && S.selected) {
    e.preventDefault()
    deleteSelected()
  } else if (e.key === 'c' && (e.metaKey || e.ctrlKey) && current()) {
    e.preventDefault()
    copyAddr(current()!)
  }
}

// ---------------------------------------------------------------- detail

function renderDetail(forceForm: boolean) {
  const d = $('#detail')
  const v = current()
  if (!S.isNew && !v) {
    formKey = ''
    d.replaceChildren(...banners(), emptyState())
    return
  }
  const key = S.isNew ? 'new' : v!.config.id
  if (forceForm || key !== formKey || !d.querySelector('.form')) {
    formKey = key
    d.replaceChildren(
      h('div', { class: 'detail-top', id: 'top' }),
      h('div', { id: 'banners' }),
      h(
        'div',
        { class: 'detail-body' },
        h('div', { id: 'status' }),
        buildForm(),
        h('div', { id: 'activity' }),
      ),
      h('div', { class: 'detail-foot', id: 'foot' }),
    )
  }
  renderTop()
  renderFolderField()
  $('#banners').replaceChildren(...banners())
  renderStatus()
  renderActivity()
  renderFoot()
}

// The Folder field appears once there's a folder to choose. It's rebuilt only
// when the choices change, so an open menu isn't yanked away by a refresh.
function renderFolderField() {
  const slot = document.getElementById('folder-slot')
  const c = S.draft
  if (!slot || !c) return
  const fs = folders()
  const value = folderName(c.folderId) ? c.folderId! : ''
  const sig = JSON.stringify([fs, value])
  if (slot.dataset.sig === sig) return
  slot.dataset.sig = sig
  if (!fs.length) {
    slot.replaceChildren()
    return
  }
  slot.replaceChildren(
    h('label', { for: 'f-folder' }, 'Folder'),
    h(
      'div',
      {},
      h(
        'select',
        {
          id: 'f-folder',
          'data-field': 'folderId',
          onchange: (e: Event) => {
            c.folderId = (e.target as HTMLSelectElement).value
            slot.dataset.sig = JSON.stringify([fs, c.folderId])
            markDirty()
          },
        },
        h('option', { value: '', selected: value === '' }, 'None'),
        ...fs.map((f) => h('option', { value: f.id, selected: value === f.id }, f.name)),
      ),
    ),
  )
}

function emptyState() {
  const sp = S.snap?.securePipesAvailable && !S.snap?.settings.securePipesImportDone
  return h(
    'div',
    { class: 'empty' },
    h('span', { html: icons.pipe }),
    h('h3', {}, 'Your tunnels will live here'),
    h(
      'p',
      {},
      'A tunnel makes a service on a remote server, like a database, appear on your computer. Turn it on and PipeWrench keeps it connected.',
    ),
    h(
      'div',
      { class: 'actions' },
      sp
        ? h(
            'button',
            { class: 'primary', onclick: () => openImport('securepipes') },
            'Import from Secure Pipes',
          )
        : null,
      h('button', { class: sp ? '' : 'primary', onclick: () => startNew() }, 'New Tunnel'),
      h('button', { onclick: () => openImport('sshconfig') }, 'Import from SSH config'),
      h('button', { onclick: () => openFileImport() }, 'Import from a file'),
    ),
  )
}

function renderTop() {
  const v = current()
  const top = $('#top')
  const name = S.isNew ? S.draft?.name || 'New Tunnel' : v!.config.name
  const kids: Child[] = [h('h2', {}, name)]
  if (v) {
    const sw = h('input', {
      type: 'checkbox',
      role: 'switch',
      'aria-label': v.on ? 'Turn off' : 'Turn on',
      checked: v.on,
      onchange: () => API.SetOn(v.config.id, !v.on),
    })
    kids.push(
      h(
        'label',
        { class: 'switch-label' },
        v.on ? 'On' : 'Off',
        h('span', { class: 'switch' }, sw),
      ),
    )
  }
  top.replaceChildren(...(kids.filter(Boolean) as Node[]))
}

function banners(): Node[] {
  const out: Node[] = []
  const snap = S.snap
  if (!snap) return out
  if (snap.notice) {
    out.push(
      h(
        'div',
        { class: 'banner' },
        h('p', {}, snap.notice),
        h('button', { class: 'quiet', onclick: () => API.DismissNotice() }, 'Got it'),
      ),
    )
  }
  const spBlocking = tunnels().some((v) => v.on && v.status.problem?.ownerName === 'Secure Pipes')
  if (spBlocking || (S.spRunning && tunnels().some((v) => v.on))) {
    out.push(
      h(
        'div',
        { class: 'banner warnish' },
        h(
          'p',
          {},
          'Secure Pipes is still running and may be holding the same ports. Quit Secure Pipes so PipeWrench can open them.',
        ),
      ),
    )
  }
  const exposed = tunnels().filter((v) => v.lanExposed)
  if (exposed.length && localStorage.getItem(LS_LAN_DISMISSED) !== String(exposed.length)) {
    out.push(
      h(
        'div',
        { class: 'banner warnish' },
        icon(icons.warn),
        h(
          'p',
          {},
          `${exposed.length === 1 ? '1 tunnel is' : `${exposed.length} tunnels are`} open to everyone on your network.`,
        ),
        h(
          'button',
          {
            onclick: async () => {
              const n = await API.MakePrivate([])
              showToast(`Made ${n} tunnel${n === 1 ? '' : 's'} private to this computer.`)
            },
          },
          'Make Them Private',
        ),
        h(
          'button',
          {
            class: 'quiet',
            onclick: () => {
              localStorage.setItem(LS_LAN_DISMISSED, String(exposed.length))
              render()
            },
          },
          'Keep As Is',
        ),
      ),
    )
  }
  const anyGreen = tunnels().some((v) => v.on && v.status.state === 'connected')
  if (anyGreen && !snap.settings.loginOfferShown && !snap.settings.launchAtLogin) {
    out.push(
      h(
        'div',
        { class: 'banner' },
        h('p', {}, 'Keep tunnels running after you restart?'),
        h(
          'button',
          {
            class: 'primary',
            onclick: async () => {
              try {
                await API.SetLaunchAtLogin(true)
                showToast('PipeWrench will start when you log in.')
              } catch (e) {
                showToast(errMsg(e))
              }
            },
          },
          'Start PipeWrench at Login',
        ),
        h('button', { class: 'quiet', onclick: () => API.DismissLoginOffer() }, 'Not Now'),
      ),
    )
  }
  return out
}

function statusSentence(v: TunnelView): string {
  const s = v.status
  switch (effState(v)) {
    case 'off':
      return 'Off'
    case 'connecting':
      return 'Connecting…'
    case 'connected':
      return `Connected for ${ago(s.since as unknown as string)}`
    case 'reconnecting':
      return s.message
    default:
      return s.message
  }
}

function copyAddr(v: TunnelView) {
  API.CopyText(`localhost:${v.config.localPort}`)
  showToast(`Copied localhost:${v.config.localPort}`)
}

function renderStatus() {
  const box = $('#status')
  const v = current()
  if (!v) {
    box.replaceChildren(
      h(
        'div',
        { class: 'paste' },
        h(
          'label',
          { for: 'paste' },
          'Have an ',
          h('code', { class: 'mono' }, 'ssh -L'),
          ' command? Paste it here.',
        ),
        h('textarea', {
          id: 'paste',
          placeholder: 'ssh -L 3307:localhost:3306 user@db.example.com',
          spellcheck: 'false',
          oninput: (e: Event) => onPaste((e.target as HTMLTextAreaElement).value),
        }),
        h('div', { class: 'note', id: 'paste-note' }),
      ),
    )
    return
  }
  const st = effState(v)
  const s = v.status
  const parts: Child[] = [
    h(
      'div',
      { class: 'status-line' },
      icon(stateGlyph(st, 14)),
      h('span', { class: 'sentence', role: 'status' }, statusSentence(v)),
    ),
  ]

  const addr = `localhost:${v.config.localPort}`
  if (
    st === 'connected' ||
    st === 'degraded' ||
    st === 'off' ||
    st === 'reconnecting' ||
    st === 'connecting'
  ) {
    parts.push(
      h(
        'div',
        { class: 'addr' },
        h('code', { style: st === 'connected' ? '' : 'opacity:.55' }, addr),
        h(
          'button',
          {
            class: 'quiet icon-btn',
            title: 'Copy address',
            'aria-label': 'Copy address',
            onclick: () => copyAddr(v),
          },
          icon(icons.copy),
        ),
        v.status.activeConns
          ? h(
              'span',
              { class: 'muted small' },
              `${v.status.activeConns} open connection${v.status.activeConns === 1 ? '' : 's'}`,
            )
          : null,
      ),
    )
  }

  if (st === 'off') {
    parts.push(h('div', { class: 'status-sub' }, `Turn it on and point your app at ${addr}.`))
  }

  if (st === 'reconnecting') {
    const secs = secondsUntil(s.nextRetry as unknown as string)
    parts.push(
      h(
        'div',
        { class: 'status-sub' },
        secs > 0 ? `Trying again in ${secs}s. PipeWrench will keep trying.` : 'Trying again now…',
      ),
    )
    if (/VPN/.test(s.message))
      parts.push(
        h('div', { class: 'status-sub' }, 'It will connect as soon as the server is reachable.'),
      )
    parts.push(
      h(
        'div',
        { class: 'status-actions' },
        h('button', { onclick: () => API.Retry(v.config.id) }, 'Try Now'),
      ),
    )
  }

  if (st === 'degraded') {
    parts.push(
      h(
        'div',
        { class: 'status-sub' },
        'The SSH connection is fine. Check that the service is running on the server.',
      ),
    )
    parts.push(
      h(
        'div',
        { class: 'status-actions' },
        h('button', { onclick: () => API.Retry(v.config.id) }, 'Try Again'),
      ),
    )
  }

  if (st === 'needsYou' || st === 'problem') parts.push(...fixFlow(v))

  if (S.fixError)
    parts.push(h('div', { class: 'status-sub', style: 'color:var(--red)' }, S.fixError))

  box.replaceChildren(h('div', { class: `status s-${st}` }, ...(parts.filter(Boolean) as Node[])))
}

function fixFlow(v: TunnelView): Node[] {
  const s = v.status
  const id = v.config.id
  const out: Node[] = []
  const run = async (f: () => Promise<unknown>) => {
    S.fixError = ''
    try {
      await f()
    } catch (e) {
      S.fixError = errMsg(e)
    }
    renderStatus()
  }
  const isMac = S.snap?.os === 'darwin'

  // Server identity.
  if (s.hostKey && !s.hostKey.changed) {
    out.push(
      h(
        'div',
        { class: 'status-sub' },
        `First time connecting to ${s.hostKey.host}. If you set this server up, this is expected.`,
      ),
      S.showFp
        ? h('div', { class: 'status-sub fp' }, `${s.hostKey.keyType}  ${s.hostKey.fingerprint}`)
        : null!,
      h(
        'div',
        { class: 'status-actions' },
        h(
          'button',
          { class: 'primary', onclick: () => run(() => API.TrustHostKey(id)) },
          'Trust and Connect',
        ),
        h(
          'button',
          { class: 'link', onclick: () => ((S.showFp = !S.showFp), renderStatus()) },
          S.showFp ? 'Hide fingerprint' : 'Show fingerprint',
        ),
      ),
    )
    return out.filter(Boolean)
  }
  if (s.hostKey && s.hostKey.changed) {
    out.push(
      h(
        'div',
        { class: 'status-sub' },
        "This happens when a server is rebuilt, or if someone is intercepting your connection. If you didn't expect it, ask whoever runs the server before trusting it.",
      ),
      S.showFp || S.confirmChange
        ? h(
            'div',
            { class: 'status-sub fp' },
            h('div', {}, `Before: ${s.hostKey.oldFingerprint}`),
            h('div', {}, `Now:    ${s.hostKey.fingerprint}`),
          )
        : null!,
      h(
        'div',
        { class: 'status-actions' },
        S.confirmChange
          ? h(
              'button',
              {
                class: 'danger',
                onclick: () =>
                  run(async () => {
                    await API.TrustHostKey(id)
                    S.confirmChange = false
                  }),
              },
              'Yes, Trust the New Identity',
            )
          : h(
              'button',
              { class: 'danger', onclick: () => ((S.confirmChange = true), renderStatus()) },
              'Trust New Identity…',
            ),
        S.confirmChange
          ? h('button', { onclick: () => ((S.confirmChange = false), renderStatus()) }, 'Cancel')
          : h(
              'button',
              { class: 'link', onclick: () => ((S.showFp = !S.showFp), renderStatus()) },
              S.showFp ? 'Hide details' : 'Show details',
            ),
      ),
    )
    return out.filter(Boolean)
  }

  // AWS.
  const need = s.need
  const profile = need?.keyPath || v.config.awsProfile || ''
  const ssoCmd = `aws sso login${profile ? ` --profile ${profile}` : ''}`
  if (need?.kind === 'awsProfile') {
    out.push(
      h(
        'div',
        { class: 'status-actions' },
        h(
          'button',
          { class: 'primary', onclick: () => focusField('awsProfile') },
          'Choose a Profile',
        ),
      ),
    )
    return out
  }
  const known = awsProfiles.find((p) => p.name === (profile || 'default'))
  if (need?.kind === 'awsSignIn' && known && !known.sso) {
    out.push(
      h(
        'div',
        { class: 'status-sub' },
        'This profile doesn’t sign in with AWS SSO. Fix its credentials (for example in a terminal), then try again.',
      ),
      h(
        'div',
        { class: 'status-actions' },
        h('button', { onclick: () => API.Retry(id) }, 'Try Again'),
      ),
    )
    return out
  }
  if (need?.kind === 'awsSignIn') {
    const waiting = awsSignIn && awsSignIn.profile === (profile || 'default')
    out.push(
      waiting
        ? h(
            'div',
            { class: 'status-sub' },
            'Finish signing in in your browser. Check it shows the code ',
            h('code', { class: 'mono' }, awsSignIn!.code),
            '. The tunnel connects by itself when you’re done.',
          )
        : h('div', { class: 'status-sub' }, 'It connects by itself as soon as you’re signed in.'),
      h(
        'div',
        { class: 'status-actions' },
        h(
          'button',
          {
            class: 'primary',
            onclick: () =>
              run(async () => {
                const pr = await API.AWSSignIn(profile)
                awsSignIn = { profile: pr.profile, code: pr.userCode }
              }),
          },
          waiting ? 'Open Sign-In Again' : 'Sign in to AWS',
        ),
        h(
          'button',
          {
            class: 'link',
            onclick: () => {
              API.CopyText(ssoCmd)
              showToast(`Copied ${ssoCmd}`)
            },
          },
          'Copy command instead',
        ),
      ),
    )
    return out
  }
  if (need?.kind === 'awsMFA') {
    out.push(
      h(
        'div',
        { class: 'status-sub' },
        'PipeWrench can’t ask for MFA codes yet. Sign in for this profile in a terminal, or use a profile that signs in with SSO.',
      ),
      h(
        'div',
        { class: 'status-actions' },
        h('button', { onclick: () => API.Retry(id) }, 'Try Again'),
      ),
    )
    return out
  }
  if (need?.kind === 'awsRegion') {
    out.push(
      h(
        'div',
        { class: 'status-actions' },
        h(
          'button',
          { class: 'primary', onclick: () => focusField('awsRegion') },
          'Choose a Region',
        ),
      ),
    )
    return out
  }
  if (s.problem?.kind === 'awsDenied') {
    out.push(
      h(
        'div',
        { class: 'status-sub' },
        'Ask whoever manages your AWS account for Session Manager access to this instance. PipeWrench checks again every minute.',
      ),
      h(
        'div',
        { class: 'status-actions' },
        h('button', { onclick: () => API.Retry(id) }, 'Try Again'),
      ),
    )
    return out
  }
  if (s.problem?.kind === 'ssmAmbiguous') {
    out.push(
      h(
        'div',
        { class: 'status-actions' },
        h(
          'button',
          { class: 'primary', onclick: () => focusField('ssmTarget') },
          'Use an Instance ID',
        ),
        h('button', { onclick: () => API.Retry(id) }, 'Try Again'),
      ),
    )
    return out
  }

  // Credentials.
  if (need?.kind === 'passphrase') {
    const inp = h('input', {
      type: 'password',
      placeholder: 'Passphrase',
      'aria-label': `Passphrase for ${need.keyPath}`,
    })
    const rem = h('input', { type: 'checkbox', checked: true })
    const submit = () =>
      run(async () => {
        await API.ProvidePassphrase(need.keyPath!, inp.value, rem.checked)
        inp.value = ''
      })
    inp.addEventListener('keydown', (e) => e.key === 'Enter' && submit())
    out.push(
      h('div', { class: 'status-sub' }, `Enter the passphrase for ${tilde(need.keyPath!)}.`),
      h(
        'div',
        { class: 'inline-field' },
        inp,
        h('button', { class: 'primary', onclick: submit }, 'Unlock'),
        h(
          'label',
          { class: 'check' },
          rem,
          isMac ? 'Remember in Keychain' : 'Remember in Credential Manager',
        ),
      ),
    )
    if (isMac)
      out.push(
        h(
          'div',
          { class: 'status-actions' },
          h(
            'button',
            { class: 'link', onclick: () => run(() => API.LoadKeychainKeys()) },
            'Or load my keys from macOS Keychain',
          ),
        ),
      )
    setTimeout(() => inp.focus(), 20)
    return out
  }
  if (need?.kind === 'password') {
    const inp = h('input', {
      type: 'password',
      placeholder: 'Password',
      'aria-label': 'SSH password',
    })
    const rem = h('input', { type: 'checkbox', checked: true })
    const submit = () =>
      run(async () => {
        await API.ProvidePassword(id, inp.value, rem.checked)
        inp.value = ''
      })
    inp.addEventListener('keydown', (e) => e.key === 'Enter' && submit())
    out.push(
      h(
        'div',
        { class: 'status-sub' },
        `Enter the password for ${v.config.sshUser}@${v.config.sshHost}.`,
      ),
      h(
        'div',
        { class: 'inline-field' },
        inp,
        h('button', { class: 'primary', onclick: submit }, 'Connect'),
        h(
          'label',
          { class: 'check' },
          rem,
          isMac ? 'Remember in Keychain' : 'Remember in Credential Manager',
        ),
      ),
    )
    return out
  }
  if (need?.kind === 'agentEmpty') {
    out.push(
      h(
        'div',
        { class: 'status-sub' },
        "PipeWrench couldn't find a key to sign in with. It will connect by itself once your key is loaded.",
      ),
      h(
        'div',
        { class: 'status-actions' },
        isMac
          ? h(
              'button',
              { class: 'primary', onclick: () => run(() => API.LoadKeychainKeys()) },
              'Load from macOS Keychain',
            )
          : null!,
        h('button', { onclick: () => focusField('auth') }, 'Choose a Key…'),
      ),
    )
    return out.filter(Boolean)
  }
  if (need?.kind === 'keyRejected') {
    out.push(
      h(
        'div',
        { class: 'status-actions' },
        h('button', { onclick: () => focusField('auth') }, 'Choose Another Key…'),
        h('button', { onclick: () => focusField('auth') }, 'Use a Password…'),
        h('button', { class: 'quiet', onclick: () => API.Retry(id) }, 'Try Again'),
      ),
    )
    return out
  }

  // Ports.
  const p = s.problem
  if (p?.kind === 'portInUse') {
    const owner = tunnels().find((t) => t.config.id === p.ownerTunnelId)
    if (owner) {
      out.push(
        h(
          'div',
          { class: 'status-sub' },
          `“${owner.config.name}” is using port ${p.port}. Only one can be on at a time.`,
        ),
        h(
          'div',
          { class: 'status-actions' },
          h(
            'button',
            { class: 'primary', onclick: () => run(() => API.TakeOverPort(id)) },
            `Turn Off “${owner.config.name}” and Use This`,
          ),
        ),
      )
    } else {
      out.push(
        h(
          'div',
          { class: 'status-sub' },
          p.ownerName === 'Secure Pipes'
            ? 'Quit Secure Pipes and this tunnel will start by itself.'
            : 'It will start by itself when the port is free.',
        ),
        h(
          'div',
          { class: 'status-actions' },
          h(
            'button',
            { class: 'primary', onclick: () => run(() => API.UseFreePort(id)) },
            'Use Another Port',
          ),
          h('button', { onclick: () => API.Retry(id) }, 'Try Again'),
        ),
      )
    }
  }
  return out
}

function tilde(p: string) {
  return p.replace(/^\/Users\/[^/]+/, '~').replace(/^C:\\Users\\[^\\]+/i, '~')
}

function focusField(name: string) {
  const el = document.querySelector<HTMLElement>(`[data-field="${name}"]`)
  const more = el?.closest('details')
  if (more) (more as HTMLDetailsElement).open = true
  el?.focus()
}

function renderActivity() {
  const box = $('#activity')
  const v = current()
  if (!v) {
    box.replaceChildren()
    return
  }
  const existing = box.querySelector('details') as HTMLDetailsElement | null
  const open = existing?.open ?? false
  const details = h(
    'details',
    {
      class: 'more',
      open,
      ontoggle: async (e: Event) => {
        if ((e.target as HTMLDetailsElement).open) fillActivity()
      },
    },
    h('summary', {}, icon(icons.chevron), 'Activity'),
    h('ul', { class: 'activity', id: 'activity-list' }),
    h(
      'div',
      { style: 'margin:8px 0 0 144px;display:flex;gap:8px' },
      h(
        'button',
        {
          class: 'small',
          onclick: async () => {
            const items = await API.Activity(v.config.id)
            API.CopyText((items ?? []).map((a) => `${a.time}  ${a.message}`).join('\n'))
            showToast('Copied activity log')
          },
        },
        'Copy Log',
      ),
      h('button', { class: 'small quiet', onclick: () => API.OpenLogs() }, 'Open Log Folder'),
    ),
  )
  box.replaceChildren(details)
  if (open) fillActivity()
}

async function fillActivity() {
  const v = current()
  const ul = document.getElementById('activity-list')
  if (!v || !ul) return
  const items = ((await API.Activity(v.config.id)) ?? []).slice(-20).reverse()
  ul.replaceChildren(
    ...(items.length
      ? items.map((a) =>
          h(
            'li',
            {},
            h('time', {}, new Date(a.time as unknown as string).toLocaleTimeString()),
            a.message,
          ),
        )
      : [h('li', {}, 'Nothing yet.')]),
  )
}

function renderFoot() {
  const foot = $('#foot')
  const v = current()
  const on = v?.on ?? false
  const kids: Child[] = []
  if (v) {
    kids.push(
      h('button', { class: 'quiet', onclick: () => duplicate() }, 'Duplicate'),
      h('button', { class: 'quiet danger', onclick: () => deleteSelected() }, 'Delete'),
    )
  } else {
    kids.push(h('button', { class: 'quiet', onclick: () => cancelNew() }, 'Cancel'))
  }
  kids.push(h('span', { class: 'spacer' }))
  if (S.dirty || S.isNew) {
    if (v) kids.push(h('button', { onclick: () => revert() }, 'Revert'))
    const label = S.isNew ? 'Save & Turn On' : on ? 'Save & Restart' : 'Save'
    kids.push(h('button', { class: 'primary', onclick: () => save(), title: '⌘S' }, label))
  }
  foot.replaceChildren(...(kids.filter(Boolean) as Node[]))
}

// ---------------------------------------------------------------- form

function serverString(c: Connection) {
  const host = c.sshHost || ''
  const user = c.sshUser ? `${c.sshUser}@` : ''
  const port = c.sshPort && c.sshPort !== 22 ? `:${c.sshPort}` : ''
  return host ? `${user}${host}${port}` : user
}

function parseServer(s: string) {
  let rest = s.trim().replace(/^ssh:\/\//, '')
  let user = ''
  const at = rest.lastIndexOf('@')
  if (at >= 0) {
    user = rest.slice(0, at)
    rest = rest.slice(at + 1)
  }
  let port = 22
  const m = rest.match(/^\[(.+)\]:(\d+)$/) || rest.match(/^([^:]+):(\d+)$/)
  if (m) {
    rest = m[1]
    port = Number(m[2])
  }
  return { user, host: rest, port }
}

function autoName() {
  const c = S.draft!
  if (S.nameTouched || !S.isNew) return
  const ssmLabel = (c.ssmTarget || '').startsWith('tag:')
    ? (c.ssmTarget || '').split('=').slice(1).join('=')
    : c.ssmTarget || ''
  const short =
    c.transport === 'ssm'
      ? ssmLabel
      : /^\d+\.\d+\.\d+\.\d+$/.test(c.sshHost)
        ? c.sshHost
        : (c.sshHost || '').split('.')[0]
  const svc = presetName(c.remotePort) || (c.remotePort ? String(c.remotePort) : '')
  c.name = [short ? short[0].toUpperCase() + short.slice(1) : '', svc].filter(Boolean).join(' ')
  const nameInput = document.querySelector<HTMLInputElement>('[data-field="name"]')
  if (nameInput) nameInput.value = c.name
  renderTop()
}

function markDirty() {
  if (!S.dirty) {
    S.dirty = true
    renderFoot()
  }
}

function fieldErr(name: string) {
  return h('div', { class: 'err', 'data-err': name }, S.errors[name] ?? '')
}

function showErrors() {
  document.querySelectorAll<HTMLElement>('[data-err]').forEach((el) => {
    el.textContent = S.errors[el.dataset.err!] ?? ''
  })
  document.querySelectorAll<HTMLInputElement>('[data-field]').forEach((el) => {
    const f = el.dataset.field!
    const map: Record<string, string[]> = { server: ['sshHost', 'sshUser', 'sshPort'] }
    const keys = map[f] ?? [f]
    el.classList.toggle(
      'invalid',
      keys.some((k) => S.errors[k]),
    )
  })
}

async function validate() {
  if (!S.draft) return
  const errs = await API.Validate(S.draft)
  S.errors = {}
  for (const e of errs ?? []) S.errors[e.field] = e.error
  showErrors()
}

function buildForm(): HTMLElement {
  const c = S.draft!
  const isMac = S.snap?.os === 'darwin'
  const onBlur = () => validate()
  const inp = (field: string, attrs: Attrs, set: (v: string) => void) =>
    h('input', {
      type: 'text',
      'data-field': field,
      spellcheck: 'false',
      autocomplete: 'off',
      ...attrs,
      oninput: (e: Event) => {
        set((e.target as HTMLInputElement).value)
        markDirty()
      },
      onblur: onBlur,
    })

  const hostsList = h(
    'datalist',
    { id: 'ssh-hosts' },
    ...S.hosts.map((hh) =>
      h('option', { value: hh.alias }, `${hh.user ? hh.user + '@' : ''}${hh.hostName}`),
    ),
  )
  const portsList = h(
    'datalist',
    { id: 'ports' },
    ...PRESETS.map(([p, n]) => h('option', { value: String(p) }, n)),
  )

  const server = inp(
    'server',
    {
      class: 'grow',
      value: serverString(c),
      placeholder: 'user@server.example.com',
      list: 'ssh-hosts',
      'aria-label': 'SSH server',
    },
    (val) => {
      const alias = S.hosts.find((hh) => hh.alias === val.trim())
      if (alias) {
        c.sshHost = alias.hostName
        c.sshUser = alias.user || c.sshUser
        c.sshPort = alias.port || 22
        if (alias.identityFile) {
          c.identityFile = alias.identityFile
        }
        server.value = serverString(c)
        jumpNote.textContent = alias.usesJump
          ? "This host uses a jump host. Jump hosts aren't supported yet."
          : ''
      } else {
        const p = parseServer(val)
        c.sshUser = p.user
        c.sshHost = p.host
        c.sshPort = p.port
      }
      autoName()
    },
  )
  const jumpNote = h('div', { class: 'hint' })

  const auth = h(
    'select',
    {
      'data-field': 'auth',
      'aria-label': 'Sign in',
      onchange: (e: Event) => {
        c.authMethod = (e.target as HTMLSelectElement).value
        keyRow.style.display = c.authMethod === 'key' ? '' : 'none'
        markDirty()
      },
    },
    h(
      'option',
      { value: 'auto', selected: c.authMethod === 'auto' || !c.authMethod },
      'Sign in automatically',
    ),
    h('option', { value: 'key', selected: c.authMethod === 'key' }, 'Use a specific key'),
    h('option', { value: 'agent', selected: c.authMethod === 'agent' }, 'Use ssh-agent only'),
    h('option', { value: 'password', selected: c.authMethod === 'password' }, 'Use a password'),
  )
  const keyInput = inp(
    'identityFile',
    {
      class: 'grow',
      value: c.identityFile ?? '',
      placeholder: '~/.ssh/id_ed25519',
      'aria-label': 'Key file',
    },
    (v) => (c.identityFile = v),
  )
  const keyRow = h(
    'div',
    { class: 'field-row', style: c.authMethod === 'key' || c.identityFile ? '' : 'display:none' },
    keyInput,
  )
  if (c.identityFile && c.authMethod !== 'key') keyRow.style.display = ''

  const lanMode =
    c.localBind === '127.0.0.1' || c.localBind === 'localhost' || c.localBind === '::1'
      ? 'local'
      : c.localBind === '*' || c.localBind === '0.0.0.0'
        ? 'lan'
        : 'custom'
  const lanWarn = h(
    'div',
    { class: 'hint', style: 'color:var(--amber)' },
    lanMode === 'local' ? '' : 'Anyone on your Wi-Fi or network can connect to this port.',
  )
  const openOn = h(
    'select',
    {
      'data-field': 'localBind',
      'aria-label': 'Open it on',
      onchange: (e: Event) => {
        const val = (e.target as HTMLSelectElement).value
        if (val === 'local') c.localBind = '127.0.0.1'
        if (val === 'lan') c.localBind = '*'
        if (val === 'custom') {
          focusField('customBind')
        }
        lanWarn.textContent =
          val === 'local' ? '' : 'Anyone on your Wi-Fi or network can connect to this port.'
        customBind.value = c.localBind
        markDirty()
      },
    },
    h(
      'option',
      { value: 'local', selected: lanMode === 'local' },
      isMac ? 'This Mac only' : 'This PC only',
    ),
    h('option', { value: 'lan', selected: lanMode === 'lan' }, 'Everyone on my network'),
    h('option', { value: 'custom', selected: lanMode === 'custom' }, 'A specific address…'),
  )
  const customBind = inp(
    'customBind',
    { value: c.localBind, class: 'grow', placeholder: '127.0.0.1', 'aria-label': 'Bind address' },
    (v) => (c.localBind = v),
  )

  const num = (field: string, val: number, set: (n: number) => void, extra: Attrs = {}) =>
    inp(
      field,
      { class: 'port', inputmode: 'numeric', value: val ? String(val) : '', ...extra },
      (v) => set(Number(v.replace(/\D/g, '')) || 0),
    )

  const remotePort = num(
    'remotePort',
    c.remotePort,
    (n) => {
      const followed = !c.localPort || c.localPort === lastRemote
      c.remotePort = n
      if (followed && S.isNew) {
        c.localPort = n
        localPort.value = n ? String(n) : ''
      }
      lastRemote = n
      svcName.textContent = presetName(n) ?? ''
      autoName()
    },
    { list: 'ports', placeholder: '3306', 'aria-label': 'Service port' },
  )
  let lastRemote = c.remotePort
  const svcName = h('span', { class: 'muted small' }, presetName(c.remotePort) ?? '')
  const localPort = num('localPort', c.localPort, (n) => (c.localPort = n), {
    placeholder: '3307',
    'aria-label': 'Local port',
  })

  const isSSM = c.transport === 'ssm'
  const setTransport = (t: string) => {
    if ((t === 'ssm') === isSSM) return
    c.transport = t === 'ssm' ? 'ssm' : ''
    // "localhost" as seen from an AWS instance is rarely what's meant.
    if (c.transport === 'ssm' && c.remoteHost === 'localhost') c.remoteHost = ''
    if (!c.transport && !c.remoteHost) c.remoteHost = 'localhost'
    S.dirty = true
    render(true)
    focusField(c.transport === 'ssm' ? 'ssmTarget' : 'server')
  }
  const seg = (val: string, label: string) =>
    h(
      'label',
      { class: 'seg-opt' },
      h('input', {
        type: 'radio',
        name: 'transport',
        value: val,
        checked: (val === 'ssm') === isSSM,
        onchange: () => setTransport(val),
      }),
      h('span', {}, label),
    )
  const transport = h(
    'div',
    { class: 'segmented', role: 'radiogroup', 'aria-label': 'Connect through' },
    seg('ssh', 'SSH server'),
    seg('ssm', 'AWS Session Manager'),
  )

  const profilesList = h(
    'datalist',
    { id: 'aws-profiles' },
    ...awsProfiles.map((p) =>
      h('option', { value: p.name }, [p.region, p.sso ? 'SSO' : ''].filter(Boolean).join(' · ')),
    ),
  )
  const profileRegion = () =>
    awsProfiles.find((p) => p.name === (c.awsProfile || 'default'))?.region
  const region = inp(
    'awsRegion',
    {
      class: 'region',
      value: c.awsRegion ?? '',
      placeholder: profileRegion() || 'us-east-1',
      'aria-label': 'AWS region',
    },
    (val) => (c.awsRegion = val.trim()),
  )
  const ssmFields: Node[] = isSSM
    ? [
        h('label', { for: 'f-target' }, 'Target'),
        h(
          'div',
          {},
          inp(
            'ssmTarget',
            {
              id: 'f-target',
              class: 'grow',
              style: 'width:100%',
              value: c.ssmTarget ?? '',
              placeholder: 'i-0123456789abcdef0 or tag:Name=my-runner',
              'aria-label': 'Target instance',
            },
            (val) => {
              c.ssmTarget = val.trim()
              autoName()
            },
          ),
          h(
            'div',
            { class: 'hint' },
            'The instance to go through. With tag:Name=… PipeWrench finds it by name, so a replaced instance just works.',
          ),
          fieldErr('ssmTarget'),
        ),
        h('label', { for: 'f-profile' }, 'AWS sign-in'),
        h(
          'div',
          {},
          h(
            'div',
            { class: 'field-row' },
            inp(
              'awsProfile',
              {
                id: 'f-profile',
                class: 'grow',
                value: c.awsProfile ?? '',
                placeholder: 'default',
                list: 'aws-profiles',
                'aria-label': 'AWS profile',
              },
              (val) => {
                c.awsProfile = val.trim()
                region.placeholder = profileRegion() || 'us-east-1'
              },
            ),
            region,
          ),
          h(
            'div',
            { class: 'hint' },
            'A profile from your AWS config, and its region. PipeWrench never stores AWS credentials.',
          ),
          fieldErr('awsProfile'),
          fieldErr('awsRegion'),
        ),
      ]
    : []

  const v = current()
  const sharedNote = v?.sharesPortWith?.length
    ? h(
        'div',
        { class: 'hint' },
        `Also used by ${v.sharesPortWith.join(', ')}. Only one can be on at a time.`,
      )
    : null

  return h(
    'div',
    { class: 'form' },
    hostsList,
    portsList,
    profilesList,
    h('label', { for: 'f-name' }, 'Name'),
    h(
      'div',
      {},
      inp(
        'name',
        {
          id: 'f-name',
          class: 'grow',
          value: c.name,
          placeholder: 'Staging MySQL',
          style: 'width:100%',
        },
        (val) => {
          c.name = val
          S.nameTouched = true
          renderTop()
        },
      ),
      fieldErr('name'),
    ),
    h('div', { id: 'folder-slot', style: 'display:contents' }),
    h('label', {}, 'Connect through'),
    h('div', {}, transport, fieldErr('transport')),
    ...ssmFields,
    isSSM ? null : h('label', {}, 'Server'),
    isSSM
      ? null
      : h(
          'div',
          {},
          h('div', { class: 'field-row' }, server),
          jumpNote,
          fieldErr('sshHost'),
          fieldErr('sshUser'),
          fieldErr('sshPort'),
          h('div', { class: 'field-row', style: 'margin-top:8px' }, auth),
          h('div', { style: 'margin-top:8px' }, keyRow),
          fieldErr('identityFile'),
        ),
    isSSM ? h('label', {}, 'Service') : h('label', {}, 'Service on', h('br'), 'the server'),
    h(
      'div',
      {},
      h(
        'div',
        { class: 'field-row' },
        inp(
          'remoteHost',
          {
            class: 'grow',
            value: c.remoteHost,
            placeholder: isSSM ? 'db.internal.example.com' : 'localhost',
            'aria-label': 'Service host',
          },
          (val) => (c.remoteHost = val),
        ),
        h('span', { class: 'colon' }, ':'),
        remotePort,
        svcName,
      ),
      h(
        'div',
        { class: 'hint' },
        isSSM
          ? 'As seen from the target instance, e.g. a private database endpoint.'
          : 'As seen from the server. Usually localhost.',
      ),
      fieldErr('remoteHost'),
      fieldErr('remotePort'),
    ),
    h('label', {}, 'Open it on'),
    h(
      'div',
      {},
      h('div', { class: 'field-row' }, openOn, h('span', { class: 'colon' }, ':'), localPort),
      lanWarn,
      sharedNote,
      fieldErr('localPort'),
      fieldErr('localBind'),
    ),
    h('span', {}),
    h(
      'label',
      { class: 'check', style: 'color:var(--text)' },
      h('input', {
        type: 'checkbox',
        checked: c.startOnLaunch,
        onchange: (e: Event) => {
          c.startOnLaunch = (e.target as HTMLInputElement).checked
          markDirty()
        },
      }),
      'Turn on when PipeWrench starts',
    ),
    h(
      'details',
      { class: 'more', open: lanMode === 'custom' },
      h('summary', {}, icon(icons.chevron), 'More options'),
      h(
        'div',
        { class: 'inner' },
        h('span', {}),
        h(
          'label',
          { class: 'check', style: 'color:var(--text)' },
          h('input', {
            type: 'checkbox',
            checked: c.showInMenu,
            onchange: (e: Event) => {
              c.showInMenu = (e.target as HTMLInputElement).checked
              markDirty()
            },
          }),
          'Show in the menu bar',
        ),
        h('label', {}, 'Bind address'),
        h(
          'div',
          {},
          h('div', { class: 'field-row' }, customBind),
          h(
            'div',
            { class: 'hint' },
            'Advanced. An IP address on this computer, * for all, or localhost.',
          ),
        ),
      ),
    ),
  )
}

async function onPaste(text: string) {
  const note = document.getElementById('paste-note')!
  if (!text.trim()) {
    note.textContent = ''
    return
  }
  const r = await API.ParseSSHCommand(text)
  if (r.error) {
    note.textContent = r.error
    return
  }
  const first = r.tunnels?.[0]
  if (!first) return
  first.id = ''
  S.draft = { ...S.draft!, ...first, id: '' } as Connection
  S.nameTouched = false
  S.dirty = true
  const notes = [...(r.notes ?? [])]
  if ((r.tunnels?.length ?? 0) > 1)
    notes.unshift(
      `This command has ${r.tunnels!.length} forwards; filled in the first. Save it, then paste again for the others.`,
    )
  render(true)
  autoName()
  const n = document.getElementById('paste-note')
  if (n)
    n.textContent = notes.length
      ? notes.join(' ')
      : 'Filled in from your command. Check it and save.'
  const ta = document.getElementById('paste') as HTMLTextAreaElement | null
  if (ta) ta.value = text
}

// ---------------------------------------------------------------- actions

async function save() {
  if (!S.draft) return
  const v = current()
  const restart = Boolean(v?.on)
  try {
    const res = await API.Save(S.draft, restart, S.isNew)
    if (res.errors?.length) {
      S.errors = {}
      for (const e of res.errors) S.errors[e.field] = e.error
      showErrors()
      return
    }
    S.isNew = false
    S.dirty = false
    S.selected = res.tunnel.id
    await refresh()
    reveal(res.tunnel.id)
    select(res.tunnel.id)
    if (res.pendingRestart) showToast("Saved. Changes apply next time it's turned on.")
  } catch (e) {
    showToast(errMsg(e))
  }
}

function revert() {
  S.dirty = false
  select(S.selected)
}

function cancelNew() {
  S.isNew = false
  S.dirty = false
  S.draft = null
  S.selected = tunnels()[0]?.config.id ?? null
  select(S.selected)
}

async function deleteSelected() {
  const v = current()
  if (!v) return
  const ids = [...document.querySelectorAll<HTMLElement>('.row[data-id]')].map((r) => r.dataset.id!)
  const i = ids.indexOf(v.config.id)
  const next = ids[i + 1] ?? ids[i - 1] ?? null
  await API.Remove(v.config.id)
  S.dirty = false
  S.selected = next
  await refresh()
  select(next)
  showToast(`Deleted “${v.config.name}”`, {
    label: 'Undo',
    run: async () => {
      const c = await API.Undo()
      await refresh()
      select(c.id)
    },
  })
}

async function duplicate() {
  const v = current()
  if (!v) return
  const c = await API.Duplicate(v.config.id)
  await refresh()
  select(c.id)
}

// ---------------------------------------------------------------- sheets

async function openSheet(kind: SheetKind) {
  S.sheet = kind
  if (kind === 'settings' || kind === 'about') {
    S.claude = await API.ClaudeSetupInfo()
    S.claudeResult = ''
    S.update = await API.UpdateStatus()
  }
  renderSheet()
}

async function openImport(src: 'securepipes' | 'sshconfig') {
  S.importSource = src
  try {
    S.importPreview =
      src === 'securepipes' ? await API.PreviewSecurePipes() : await API.PreviewSSHConfig()
  } catch (e) {
    showToast(errMsg(e))
    return
  }
  S.importChecked = new Set((S.importPreview.tunnels ?? []).map((t) => t.id))
  S.importPrivate = false
  S.sheet = 'import'
  renderSheet()
}

// Opens a .pipewrench file (dialog, or text dropped on the window) and shows
// the import preview.
async function openFileImport(text?: string) {
  let p: FilePreview | null
  try {
    p = text === undefined ? await API.OpenTunnelFile() : await API.PreviewTunnelFile(text)
  } catch (e) {
    showToast(errMsg(e))
    return
  }
  if (!p) return // cancelled
  S.importSource = 'file'
  S.filePreview = p
  S.importPreview = p
  const tunnels = p.tunnels ?? []
  S.importChecked = new Set(tunnels.map((t) => t.id))
  // Files come from someone else: default to private (SHARE-PLAN S4).
  S.importPrivate = true
  S.fileUser = p.defaultUser
  S.fileProfiles = {}
  for (const name of p.missingProfiles ?? []) S.fileProfiles[name] = ''
  S.sheet = 'import'
  renderSheet()
}

function openExport() {
  S.exportChecked = new Set(S.selected && !S.isNew ? [S.selected] : [])
  S.exportUsers = true
  S.sheet = 'export'
  renderSheet()
}

function exportSheet() {
  const gs = groups(tunnels())
  const btn = h('button', { class: 'primary' }, '') as HTMLButtonElement
  const update = () => {
    const n = S.exportChecked.size
    btn.textContent = n ? `Export ${n} Tunnel${n === 1 ? '' : 's'}…` : 'Export…'
    btn.disabled = n === 0
  }
  btn.addEventListener('click', async () => {
    try {
      const path = await API.ExportTunnels([...S.exportChecked], S.exportUsers)
      if (!path) return
      closeSheet()
      showToast(`Saved ${path.split(/[\\/]/).pop()}. Send it to your colleague.`)
    } catch (e) {
      showToast(errMsg(e))
    }
  })
  update()
  const boxes = new Map<string, HTMLInputElement>()
  const groupBoxes: Array<{ box: HTMLInputElement; ids: string[] }> = []
  const syncGroups = () => {
    for (const g of groupBoxes) {
      const n = g.ids.filter((id) => S.exportChecked.has(id)).length
      g.box.checked = n === g.ids.length
      g.box.indeterminate = n > 0 && n < g.ids.length
    }
  }
  const list = h(
    'div',
    { class: 'import-list' },
    ...gs.flatMap((g) => {
      const ids = g.items.map((v) => v.config.id)
      const gbox = h('input', {
        type: 'checkbox',
        onchange: (e: Event) => {
          const on = (e.target as HTMLInputElement).checked
          for (const id of ids) {
            if (on) S.exportChecked.add(id)
            else S.exportChecked.delete(id)
            boxes.get(id)!.checked = on
          }
          syncGroups()
          update()
        },
      }) as HTMLInputElement
      groupBoxes.push({ box: gbox, ids })
      return [
        h(
          'label',
          { class: 'group-pick' },
          gbox,
          h('span', { class: 'nm' }, g.label),
          g.aws ? h('span', { class: 'tag' }, 'AWS') : null,
        ),
        ...g.items.map((v) => {
          const box = h('input', {
            type: 'checkbox',
            checked: S.exportChecked.has(v.config.id),
            onchange: (e: Event) => {
              if ((e.target as HTMLInputElement).checked) S.exportChecked.add(v.config.id)
              else S.exportChecked.delete(v.config.id)
              syncGroups()
              update()
            },
          }) as HTMLInputElement
          boxes.set(v.config.id, box)
          return h(
            'label',
            { class: 'indent' },
            box,
            h('span', { class: 'nm' }, v.config.name),
            h('span', { class: 'sub' }, `localhost:${v.config.localPort}`),
          )
        }),
      ]
    }),
  )
  syncGroups()
  const title = 'Share tunnels with a colleague'
  return h(
    'div',
    { class: 'sheet', role: 'dialog', 'aria-label': title },
    h(
      'header',
      {},
      h('h3', {}, title),
      h(
        'button',
        { class: 'quiet icon-btn', 'aria-label': 'Close', onclick: closeSheet },
        icon(icons.close),
      ),
    ),
    h(
      'div',
      { class: 'body' },
      h(
        'p',
        { class: 'muted small' },
        'Choose the tunnels to put in the file. They can import it on Mac or Windows.',
      ),
      list,
      h(
        'div',
        { class: 'notes' },
        h(
          'label',
          { class: 'check', style: 'display:flex;color:var(--text)' },
          h('input', {
            type: 'checkbox',
            checked: S.exportUsers,
            onchange: (e: Event) => (S.exportUsers = (e.target as HTMLInputElement).checked),
          }),
          'Include sign-in names (leave on if your team shares logins like ubuntu)',
        ),
        h(
          'div',
          { class: 'note-row muted' },
          h('span', { style: 'width:13px' }),
          'Not included: passwords, key files and AWS sign-ins. Your colleague signs in as themselves.',
        ),
      ),
    ),
    h('footer', {}, h('button', { onclick: closeSheet }, 'Cancel'), btn),
  )
}

// The importer's own username and AWS profiles (SHARE-PLAN S2, S3).
function fileOptions(fp: FilePreview) {
  const missing = fp.missingProfiles ?? []
  if (!fp.needsUser && !missing.length) return null
  return h(
    'div',
    { class: 'file-opts' },
    fp.needsUser
      ? h(
          'label',
          { class: 'opt' },
          h('span', {}, 'Your username on these servers'),
          h('input', {
            value: S.fileUser,
            placeholder: fp.defaultUser,
            spellcheck: 'false',
            oninput: (e: Event) => (S.fileUser = (e.target as HTMLInputElement).value),
          }),
        )
      : null,
    ...missing.map((name) =>
      h(
        'label',
        { class: 'opt' },
        h('span', {}, `You have no AWS profile “${name}”. Sign in with:`),
        h(
          'select',
          {
            onchange: (e: Event) => (S.fileProfiles[name] = (e.target as HTMLSelectElement).value),
          },
          h('option', { value: '' }, 'My default AWS sign-in'),
          ...awsProfiles.map((p) => h('option', { value: p.name }, p.name)),
        ),
      ),
    ),
  )
}

function closeSheet() {
  S.sheet = null
  renderSheet()
}

function renderSheet() {
  // Re-renders (status updates, refreshes) keep the sheet's scroll position.
  const old = document.getElementById('sheet')
  const prev = old?.querySelector('.body')?.scrollTop ?? 0
  const prevKind = old?.dataset.kind
  old?.remove()
  if (!S.sheet) return
  const body =
    S.sheet === 'settings'
      ? settingsSheet()
      : S.sheet === 'about'
        ? aboutSheet()
        : S.sheet === 'export'
          ? exportSheet()
          : importSheet()
  const backdrop = h(
    'div',
    {
      class: 'sheet-backdrop',
      id: 'sheet',
      onclick: (e: MouseEvent) => e.target === backdrop && closeSheet(),
      onkeydown: (e: KeyboardEvent) => e.key === 'Escape' && closeSheet(),
    },
    body,
  )
  backdrop.dataset.kind = S.sheet
  document.body.append(backdrop)
  const scroller = backdrop.querySelector('.body')
  if (scroller && prevKind === S.sheet) scroller.scrollTop = prev
  const rerender = prevKind === S.sheet
  setTimeout(
    () =>
      (backdrop.querySelector('button.primary, input, button') as HTMLElement | null)?.focus({
        preventScroll: rerender,
      }),
    30,
  )
}

function importSheet() {
  const p = S.importPreview!
  const list = p.tunnels ?? []
  const exposed = list.filter(
    (t) =>
      ['*', '0.0.0.0', '::'].includes(t.localBind) || !/^(127\.|localhost|::1)/.test(t.localBind),
  )
  const ports = new Map<number, number>()
  for (const t of list) ports.set(t.localPort, (ports.get(t.localPort) ?? 0) + 1)
  const shared = [...ports.entries()].filter(([, n]) => n > 1)
  const checkedCount = () => list.filter((t) => S.importChecked.has(t.id)).length
  const btn = h('button', { class: 'primary' }, '')
  const updateBtn = () => {
    const n = checkedCount()
    btn.textContent = `Import ${n} Tunnel${n === 1 ? '' : 's'}`
    ;(btn as HTMLButtonElement).disabled = n === 0
  }
  btn.addEventListener('click', async () => {
    const chosen = list.filter((t) => S.importChecked.has(t.id))
    try {
      const n =
        S.importSource === 'file'
          ? await API.ImportTunnelFile({
              ids: chosen.map((t) => t.id),
              user: S.fileUser,
              profiles: S.fileProfiles,
              makePrivate: S.importPrivate,
            })
          : await API.ImportTunnels(chosen, S.importPrivate, S.importSource === 'securepipes')
      closeSheet()
      await refresh()
      showToast(`Imported ${n} tunnel${n === 1 ? '' : 's'}. They're off until you turn them on.`)
    } catch (e) {
      showToast(errMsg(e))
    }
  })
  updateBtn()
  const plural = `${list.length} tunnel${list.length === 1 ? '' : 's'}`
  const title =
    S.importSource === 'securepipes'
      ? `Import ${plural} from Secure Pipes`
      : S.importSource === 'file'
        ? `Import ${plural} from a file`
        : `Import ${plural} from your SSH config`
  const fp = S.importSource === 'file' ? S.filePreview : null
  return h(
    'div',
    { class: 'sheet', role: 'dialog', 'aria-label': title },
    h(
      'header',
      {},
      h('h3', {}, title),
      h(
        'button',
        { class: 'quiet icon-btn', 'aria-label': 'Close', onclick: closeSheet },
        icon(icons.close),
      ),
    ),
    h(
      'div',
      { class: 'body' },
      list.length
        ? h(
            'div',
            { class: 'import-list' },
            ...list.map((t) =>
              h(
                'label',
                {},
                h('input', {
                  type: 'checkbox',
                  checked: S.importChecked.has(t.id),
                  onchange: (e: Event) => {
                    if ((e.target as HTMLInputElement).checked) S.importChecked.add(t.id)
                    else S.importChecked.delete(t.id)
                    updateBtn()
                  },
                }),
                h('span', { class: 'nm' }, t.name),
                h(
                  'span',
                  { class: 'sub' },
                  `${t.localPort} → ${t.transport === 'ssm' ? t.ssmTarget : t.sshHost}`,
                ),
              ),
            ),
          )
        : h(
            'p',
            { class: 'muted' },
            p.existing ? 'Everything here is already imported.' : 'Nothing to import.',
          ),
      fp ? fileOptions(fp) : null,
      h(
        'div',
        { class: 'notes' },
        ...(fp?.clashes ?? []).map((c) =>
          h('div', { class: 'note-row' }, h('span', { style: 'width:13px' }), `Port ${c}`),
        ),
        ...(fp?.skipped ?? []).map((c) =>
          h('div', { class: 'note-row' }, icon(icons.warn), `Skipped ${c}`),
        ),
        exposed.length
          ? h(
              'div',
              { class: 'note-row' },
              icon(icons.warn),
              h(
                'div',
                {},
                `${exposed.length} ${exposed.length === 1 ? 'is' : 'are'} open to everyone on your network. `,
                h(
                  'label',
                  { class: 'check', style: 'margin-top:6px;display:flex;color:var(--text)' },
                  h('input', {
                    type: 'checkbox',
                    checked: S.importPrivate,
                    onchange: (e: Event) =>
                      (S.importPrivate = (e.target as HTMLInputElement).checked),
                  }),
                  'Make them private to this computer (recommended)',
                ),
              ),
            )
          : null,
        ...shared.map(([port, n]) =>
          h(
            'div',
            { class: 'note-row' },
            h('span', { style: 'width:13px' }),
            `${n} tunnels share port ${port}. Only one can be on at a time. That's fine.`,
          ),
        ),
        S.importSource === 'securepipes'
          ? h(
              'div',
              { class: 'note-row' },
              h('span', { style: 'width:13px' }),
              'PipeWrench always reconnects, and checks connections faster than Secure Pipes did.',
            )
          : null,
        p.existing
          ? h(
              'div',
              { class: 'note-row' },
              h('span', { style: 'width:13px' }),
              `Already imported: ${p.existing}.`,
            )
          : null,
        ...(p.warnings ?? [])
          .filter((w) => w.tunnel && !/network|port/i.test(w.message))
          .map((w) =>
            h(
              'div',
              { class: 'note-row' },
              h('span', { style: 'width:13px' }),
              `${w.tunnel}: ${w.message}`,
            ),
          ),
        S.importSource === 'securepipes'
          ? h(
              'div',
              { class: 'note-row muted' },
              h('span', { style: 'width:13px' }),
              "Your Secure Pipes settings won't be changed.",
            )
          : null,
      ),
    ),
    h('footer', {}, h('button', { onclick: closeSheet }, 'Cancel'), btn),
  )
}

function settingsSheet() {
  const st = S.snap!.settings
  const isMac = S.snap!.os === 'darwin'
  const access = (val: string, label: string) =>
    h(
      'label',
      { class: 'radio' },
      h('input', {
        type: 'radio',
        name: 'access',
        checked: (st.assistantAccess || 'full') === val,
        onchange: () => API.UpdateSettings({ ...st, assistantAccess: val } as Settings),
      }),
      label,
    )
  const loginBox = h('input', { type: 'checkbox', checked: st.launchAtLogin })
  loginBox.addEventListener('change', async () => {
    try {
      await API.SetLaunchAtLogin(loginBox.checked)
    } catch (e) {
      loginBox.checked = !loginBox.checked
      showToast(errMsg(e))
    }
  })
  const c = S.claude
  const last = S.snap!.claudeLastUsed
    ? `Connected · last used ${ago(S.snap!.claudeLastUsed as unknown as string)} ago`
    : 'Not used yet'
  return h(
    'div',
    { class: 'sheet', role: 'dialog', 'aria-label': 'Settings' },
    h(
      'header',
      {},
      h('h3', {}, 'Settings'),
      h(
        'button',
        { class: 'quiet icon-btn', 'aria-label': 'Close', onclick: closeSheet },
        icon(icons.close),
      ),
    ),
    h(
      'div',
      { class: 'body' },
      h(
        'div',
        { class: 'settings-grid' },
        h('h4', {}, 'General'),
        h(
          'div',
          { class: 'col' },
          h(
            'label',
            { class: 'check', style: 'color:var(--text)' },
            loginBox,
            'Start PipeWrench at login',
          ),
        ),

        h('h4', {}, 'Claude'),
        h(
          'div',
          { class: 'col' },
          h('div', { class: 'muted small' }, 'Claude can:'),
          access('full', 'Manage tunnels'),
          access('readOnly', 'Only look'),
          access('off', 'Nothing'),
          h('div', { class: 'muted small' }, last, '. Claude never sees passwords or passphrases.'),
          c?.claudeOnPath
            ? h(
                'button',
                {
                  onclick: async () => {
                    try {
                      S.claudeResult = (await API.ConnectClaudeCode()) || 'Connected Claude Code.'
                    } catch (e) {
                      S.claudeResult = errMsg(e)
                    }
                    renderSheet()
                  },
                },
                'Connect Claude Code',
              )
            : h('div', { class: 'muted small' }, 'To connect Claude Code, run:'),
          S.claudeResult ? h('div', { class: 'small muted' }, S.claudeResult) : null,
          c && !c.claudeOnPath ? h('div', { class: 'cmd' }, c.command) : null,
          c
            ? h(
                'button',
                {
                  class: 'link small',
                  onclick: () => (API.CopyText(c.command), showToast('Copied')),
                },
                'Copy Claude Code command',
              )
            : null,
          c
            ? h(
                'button',
                {
                  class: 'link small',
                  onclick: () => (
                    API.CopyText(c.desktopConfig),
                    showToast('Copied — paste into claude_desktop_config.json')
                  ),
                },
                'Copy setup for Claude Desktop',
              )
            : null,
        ),

        h('h4', {}, 'Import'),
        h(
          'div',
          { class: 'col' },
          isMac && S.snap!.securePipesAvailable
            ? h('button', { onclick: () => openImport('securepipes') }, 'Import from Secure Pipes…')
            : null,
          h('button', { onclick: () => openImport('sshconfig') }, 'Import from SSH config…'),
          h('button', { onclick: () => openFileImport() }, 'Import from a file…'),
        ),

        h('h4', {}, 'Share'),
        h(
          'div',
          { class: 'col' },
          h('button', { onclick: () => openExport() }, 'Export tunnels for a colleague…'),
        ),

        h('h4', {}, 'Updates'),
        updatesSection(st),

        h('h4', {}, 'Help'),
        h(
          'div',
          { class: 'col' },
          h('button', { class: 'link', onclick: () => API.OpenLogs() }, 'Open log folder'),
          h('button', { class: 'link', onclick: () => API.OpenLink('issues') }, 'Report a problem'),
          h(
            'button',
            { class: 'link', onclick: () => openSheet('about') },
            `About PipeWrench ${S.snap!.version}`,
          ),
        ),
      ),
    ),
    h(
      'footer',
      {},
      h('button', { class: 'quiet danger', onclick: () => API.Quit() }, 'Quit PipeWrench'),
      h('span', { class: 'spacer' }),
      h('button', { class: 'primary', onclick: closeSheet }, 'Done'),
    ),
  )
}

const OS_NAMES: Record<string, string> = { darwin: 'macOS', windows: 'Windows', linux: 'Linux' }

function aboutSheet() {
  const snap = S.snap!
  const os = OS_NAMES[snap.os] ?? snap.os
  const info = `PipeWrench ${snap.version} (${os})`
  const link = (kind: string, label: string) =>
    h('button', { class: 'link', onclick: () => API.OpenLink(kind) }, label)
  const u = S.update
  return h(
    'div',
    { class: 'sheet about', role: 'dialog', 'aria-label': 'About PipeWrench' },
    h(
      'header',
      {},
      h('h3', {}, 'About PipeWrench'),
      h(
        'button',
        { class: 'quiet icon-btn', 'aria-label': 'Close', onclick: closeSheet },
        icon(icons.close),
      ),
    ),
    h(
      'div',
      { class: 'body' },
      h(
        'div',
        { class: 'about-hero' },
        h('span', { html: icons.pipe }),
        h('h2', {}, 'PipeWrench'),
        h('p', { class: 'muted' }, 'Keeps your SSH and AWS tunnels open.'),
        h(
          'div',
          { class: 'about-version' },
          h('span', { class: 'selectable' }, `Version ${snap.version}`),
          h(
            'button',
            {
              class: 'quiet icon-btn',
              title: 'Copy version info',
              'aria-label': 'Copy version info',
              onclick: () => (API.CopyText(info), showToast(`Copied “${info}”`)),
            },
            icon(icons.copy),
          ),
        ),
        u && updateLine(u) ? h('p', { class: 'small muted', role: 'status' }, updateLine(u)) : null,
      ),
      h(
        'div',
        { class: 'about-links' },
        link('repo', 'Source code on GitHub'),
        link('releaseNotes', 'What’s new in this version'),
        link('issues', 'Report a problem or suggest a feature'),
        link('website', 'Download page'),
      ),
      h(
        'p',
        { class: 'small muted about-legal' },
        '© 2026 Dave Kearney. Free and open source under the ',
        link('license', 'Apache License 2.0'),
        '. Includes the AWS Session Manager protocol from Amazon (Apache 2.0).',
      ),
    ),
    h(
      'footer',
      {},
      h('span', { class: 'spacer' }),
      h('button', { class: 'primary', onclick: closeSheet }, 'Done'),
    ),
  )
}

function updateLine(u: UpdateStatus): string {
  switch (u.state) {
    case 'checking':
      return 'Checking for updates…'
    case 'downloading':
      return `Downloading ${u.version}…`
    case 'ready':
      return u.auto
        ? `${u.version} is ready. PipeWrench restarts into it when you're not using any tunnel, or when you quit.`
        : `${u.version} is ready.`
    case 'available':
      return `${u.version} is available. ${u.message ?? ''}`
    case 'upToDate':
      return `You have the latest version (${u.current}).`
    case 'error':
      return u.message ?? "Couldn't check for updates."
    default:
      return ''
  }
}

function updatesSection(st: Settings) {
  const u = S.update
  const autoBox = h('input', { type: 'checkbox', checked: st.autoUpdate !== false })
  autoBox.addEventListener('change', () =>
    API.UpdateSettings({ ...st, autoUpdate: autoBox.checked } as Settings).catch((e) =>
      showToast(errMsg(e)),
    ),
  )
  const busy = u?.state === 'checking' || u?.state === 'downloading'
  return h(
    'div',
    { class: 'col' },
    h(
      'label',
      { class: 'check', style: 'color:var(--text)' },
      autoBox,
      'Install updates automatically',
    ),
    h(
      'div',
      { class: 'muted small' },
      'Tunnels that are on come back on after an update. Checks send only the PipeWrench version.',
    ),
    u?.state === 'ready'
      ? h('button', { class: 'primary', onclick: () => API.RestartToUpdate() }, 'Restart to Update')
      : u?.state === 'available'
        ? h('button', { onclick: () => API.OpenReleasePage() }, 'Open the Download Page')
        : h(
            'button',
            { disabled: busy || !u, onclick: () => API.CheckForUpdates() },
            'Check for Updates',
          ),
    u && updateLine(u) ? h('div', { class: 'small muted', role: 'status' }, updateLine(u)) : null,
  )
}

function renderToast() {
  document.getElementById('toast')?.remove()
  if (!S.toast) return
  const t = S.toast
  document.body.append(
    h(
      'div',
      { class: 'toast', id: 'toast', role: 'status' },
      h('span', {}, t.text),
      t.action
        ? h(
            'button',
            {
              onclick: () => {
                t.action!.run()
                S.toast = null
                renderToast()
              },
            },
            t.action.label,
          )
        : null,
    ),
  )
}

// ---------------------------------------------------------------- keys & events

document.addEventListener('keydown', (e) => {
  const mod = e.metaKey || e.ctrlKey
  if (mod && e.shiftKey && e.key.toLowerCase() === 'n') {
    e.preventDefault()
    startNewFolder()
  } else if (mod && e.key === 'n') {
    e.preventDefault()
    startNew()
  } else if (mod && e.key === 's') {
    e.preventDefault()
    if (S.dirty || S.isNew) save()
  } else if (mod && e.key === ',') {
    e.preventDefault()
    openSheet('settings')
  } else if (mod && e.key === 'f') {
    e.preventDefault()
    ;(document.getElementById('filter') as HTMLInputElement | null)?.focus()
  } else if (mod && e.key === 'd' && current()) {
    e.preventDefault()
    duplicate()
  } else if (mod && e.key === 'w') {
    e.preventDefault()
    API.HideWindow()
  } else if (e.key === 'Escape' && !S.sheet && S.dirty) {
    e.preventDefault()
    S.isNew ? cancelNew() : revert()
  }
})

Events.On('pw:changed', () => refresh())
Events.On('pw:select', (ev: { data: unknown }) => {
  const id = Array.isArray(ev.data) ? String(ev.data[0]) : String(ev.data)
  if (id)
    refresh().then(() => {
      reveal(id)
      select(id)
    })
})
Events.On('pw:settings', () => openSheet('settings'))
Events.On('pw:about', () => openSheet('about'))
Events.On('pw:update', async () => {
  S.update = await API.UpdateStatus()
  if (S.sheet === 'settings') renderSheet()
})
Events.On('pw:new', () => startNew())
// Drop a .pipewrench file anywhere on the window to import it.
window.addEventListener('dragover', (e) => {
  if (e.dataTransfer?.types.includes('Files')) e.preventDefault()
})
window.addEventListener('drop', async (e) => {
  const f = e.dataTransfer?.files?.[0]
  if (!f) return
  e.preventDefault()
  if (!f.name.toLowerCase().endsWith('.pipewrench')) {
    showToast('Drop a .pipewrench file to import tunnels.')
    return
  }
  await openFileImport(await f.text())
})

Events.On('pw:awsSignIn', (ev: { data: unknown }) => {
  const d = (Array.isArray(ev.data) ? ev.data[0] : ev.data) as { profile: string; error: string }
  awsSignIn = null
  showToast(d.error ? d.error : `Signed in to AWS (${d.profile}).`)
  refresh()
})

// Keep countdowns and "connected for" fresh without rebuilding the form.
setInterval(() => {
  if (S.snap && current()) renderStatus()
}, 1000)

;(async () => {
  S.hosts = (await API.SSHHosts()) ?? []
  awsProfiles = (await API.AWSProfiles()) ?? []
  S.spRunning = await API.SecurePipesRunning()
  await refresh()
  setInterval(async () => {
    S.spRunning = await API.SecurePipesRunning()
  }, 15000)
})()
