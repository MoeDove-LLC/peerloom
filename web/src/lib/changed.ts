// What somebody typed and has not saved yet. The one place that knows whether
// a form was changed: ui/unsaved.tsx asks it before anything is thrown away.

/** As much of an input, a select or a text area as matters here. */
export type Control = { type?: string; name?: string; value: string; checked?: boolean; files?: { length: number } | null; selectedOptions?: Iterable<{ value: string }>; validity?: { badInput?: boolean }; form?: unknown }
/** "once" is text that is shown now and never again, such as a new API key. */
export type Loss = 'typed' | 'once'

const state = (c: Control) =>
  c.type === 'checkbox' || c.type === 'radio' ? String(!!c.checked)
    : c.type === 'file' ? String(c.files?.length ?? 0)
      : c.type === 'select-multiple' ? [...(c.selectedOptions ?? [])].map((o) => o.value).join('\n')
        : c.validity?.badInput ? '\0half typed' : c.value

/** Remembers what the fields of one form or drawer held before somebody touched them. */
export class Changes {
  private before = new Map<Control, string>()
  private touched = new Set<Control>()
  private flags = new Map<object, Loss>()
  /** The forms inside a drawer. Each is saved by itself, and closing the drawer would lose them all. */
  readonly parts = new Set<Changes>()
  /** Whether a Form reports its fields here. Without one the drawer around them does. */
  attached = false
  /** The form keeps its input when only the part of the address after "?" changes. */
  stays = false

  /** Call before a field can change. Fields that were changed keep their first value, and so does a radio button, because its neighbours switch it off. */
  seen(c: Control) {
    if (!this.touched.has(c) && !(c.type === 'radio' && this.before.has(c))) this.before.set(c, state(c))
  }
  /** Call when somebody changed the field. */
  touch(c: Control) {
    if (!this.before.has(c)) this.before.set(c, c.type === 'checkbox' ? String(!c.checked) : '\0unknown')
    this.touched.add(c)
  }
  /** For input that no field shows, such as the chosen ports of a switch. */
  flag(key: object, loss: Loss | false) {
    if (loss) this.flags.set(key, loss)
    else this.flags.delete(key)
  }
  /** What would be lost now, or null. A value that was typed and taken back counts as unchanged. */
  get loss(): Loss | null {
    const found = [...this.flags.values(), ...[...this.parts].map((p) => p.loss)]
    if (found.includes('once')) return 'once'
    return found.includes('typed') || [...this.touched].some((c) => state(c) !== this.before.get(c)) ? 'typed' : null
  }
  /** After saving, or when the reader gave the input up. */
  clean() {
    this.before.clear()
    this.touched.clear()
    this.flags.clear()
    for (const p of this.parts) p.clean()
  }
}
