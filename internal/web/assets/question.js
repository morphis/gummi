// question.js — a question's words as the thread and the phone's cards say
// them: the recommended option is the one its label marks, the label is read
// without the mark, and a question that goes on past its question mark has
// the rest as its context line.

const MARK = /\s*[([]\s*recommended\s*[)\]]/i

export const isRecommended = (o) => MARK.test(o.label)
export const plainLabel = (o) => String(o.label).replace(MARK, '')

export function splitQuestion (q) {
  const s = String(q || '').trim()
  const m = /^([\s\S]*?\?)[ \t]*\n*\s*(\S[\s\S]*)$/.exec(s)
  return m && !m[1].includes('\n') ? [m[1], m[2]] : [s, '']
}

export const answerBody = (d, o) => ({ ref: d.ref, option: o.id, against: d.against?.token || '' })
