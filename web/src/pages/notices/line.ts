/** The footer is one line: what would begin a heading or a list there is an ordinary character. */
export const inOneLine = (text: string) => text.replace(/^(\d{1,9})(?=[.)]( |$))/, '$1\\').replace(/^(?=(#{1,6}|[-*+])( |$)|```|~~~)/, '\\')
