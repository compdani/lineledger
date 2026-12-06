function words(text: string): string[] {
  return text.normalize('NFD').replace(/[̀-ͯ]/g, '').toLocaleLowerCase().match(/[\p{L}\p{N}]+/gu) ?? []
}

/**
 * Laravel's account-combo order. Every query word must appear, in any order:
 * first an exact code, then a numeric code prefix, then word starts, then the
 * rest. The options keep their own order within each group.
 */
export function rankOptions<Option>(options: readonly Option[], query: string, text: (option: Option) => string): Option[] {
  const terms = words(query)
  if (!terms.length) return query.trim() ? [] : [...options]
  const whole = terms.join(' ')
  const tiers: Option[][] = [[], [], [], []]
  for (const option of options) {
    const own = words(text(option))
    const all = own.join(' ')
    if (!terms.every((term) => all.includes(term))) continue
    const code = /\d/.test(own[0] ?? '') ? own[0]! : ''
    let tier = 3
    if (code && code === whole) tier = 0
    else if (/^\d/.test(terms[0]!) && code.startsWith(terms[0]!)) tier = 1
    else if (terms.every((term) => own.some((word) => word.startsWith(term)))) tier = 2
    tiers[tier]!.push(option)
  }
  return tiers.flat()
}
