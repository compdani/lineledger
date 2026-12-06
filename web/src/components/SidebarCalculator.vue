<script setup lang="ts">
import { nextTick, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'

type Operator = '+' | '−' | '×' | '÷'
const props = defineProps<{
  open: boolean
  mode: 'standard' | 'adding_machine'
  target?: HTMLInputElement | HTMLTextAreaElement | null
}>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const display = ref('0')
const tape = ref<Array<{ sign: string; value: string; total: boolean }>>([])
const tapeElement = ref<HTMLElement | null>(null)
const pending = ref<Operator | null>(null)
const format = new Intl.NumberFormat('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
let entry = ''
let fresh = true
let accumulator: number | null = null
let total = 0

function formatted(value: number): string {
  return Number.isFinite(value) ? format.format(value) : 'Error'
}

function rounded(value: number): number {
  return Math.sign(value) * Math.round((Math.abs(value) + Number.EPSILON) * 100) / 100
}

function current(): number {
  return Number.parseFloat(entry) || 0
}

function calculate(left: number, op: Operator | null, right: number): number {
  switch (op) {
    case '+': return rounded(left + right)
    case '−': return rounded(left - right)
    case '×': return rounded(left * right)
    case '÷': return rounded(left / right)
    default: return right
  }
}

function print(sign: string, value: number, total = false): void {
  tape.value.push({ sign, value: formatted(value), total })
  void nextTick(() => {
    if (tapeElement.value) tapeElement.value.scrollTop = tapeElement.value.scrollHeight
  })
}

function enter(value: string): void {
  entry = value
  fresh = false
  display.value = entry || '0'
}

function digit(value: string): void {
  enter(fresh || entry === '0' ? value : entry + value)
}

function dot(): void {
  if (fresh) enter('0.')
  else if (!entry.includes('.')) enter((entry || '0') + '.')
}

function backspace(): void {
  if (!fresh) enter(entry.slice(0, -1))
}

function clear(): void {
  entry = ''
  fresh = true
  accumulator = null
  pending.value = null
  total = 0
  display.value = '0'
  tape.value = []
}

function standardCommit(): void {
  const value = current()
  print(pending.value ?? '', value)
  accumulator = calculate(accumulator ?? 0, pending.value, value)
  display.value = formatted(accumulator)
}

function resolveProduct(): number {
  const value = calculate(accumulator ?? 0, pending.value, current())
  accumulator = null
  pending.value = null
  return value
}

function operate(op: Operator): void {
  if (props.mode === 'standard') {
    if (!fresh) standardCommit()
    pending.value = op
  } else if (op === '+' || op === '−') {
    const value = resolveProduct()
    total = calculate(total, op, value)
    print(op, value)
    display.value = formatted(total)
  } else {
    accumulator = resolveProduct()
    pending.value = op
    display.value = formatted(accumulator)
  }
  entry = ''
  fresh = true
}

function equals(): void {
  if (props.mode === 'adding_machine') {
    if (pending.value) {
      const value = resolveProduct()
      if (Number.isFinite(value)) enter(String(value))
      display.value = formatted(value)
      return
    }
    print('✱', total, true)
    display.value = formatted(total)
    total = 0
  } else {
    if (accumulator === null && fresh) return
    if (!fresh) standardCommit()
    if (accumulator !== null) print('=', accumulator, true)
    accumulator = null
    pending.value = null
  }
  entry = ''
  fresh = true
}

function result(): string {
  return display.value.replaceAll(',', '')
}

function copy(): void {
  if (Number.isFinite(Number(result()))) void navigator.clipboard?.writeText(result()).catch(() => undefined)
}

function place(): void {
  const field = props.target
  if (!field?.isConnected || field.disabled || field.readOnly || !Number.isFinite(Number(result()))) return
  field.value = result()
  field.dispatchEvent(new Event('input', { bubbles: true }))
  field.dispatchEvent(new Event('change', { bubbles: true }))
  emit('close')
  void nextTick(() => field.focus())
}

function paste(event: ClipboardEvent): void {
  const value = Number.parseFloat((event.clipboardData?.getData('text') ?? '').replace(/[^0-9.\-]/g, ''))
  if (Number.isFinite(value)) enter(String(value))
  event.preventDefault()
}

const keyOperators: Record<string, Operator> = { '+': '+', '-': '−', '*': '×', '/': '÷' }
function keydown(event: KeyboardEvent): void {
  const key = event.key.toLowerCase()
  if (event.metaKey || event.ctrlKey) {
    if (key === 'c') copy()
    else if (key === 'enter' || key === '=') place()
    else return
  } else if (/^[0-9]$/.test(key)) digit(key)
  else if (keyOperators[key]) operate(keyOperators[key])
  else if (key === '.') dot()
  else if (key === 'backspace') backspace()
  else if (key === 'c') clear()
  else if (key === '=' || (key === 'enter' && !(event.target instanceof HTMLButtonElement))) equals()
  else return
  event.preventDefault()
}

const keypad = ['7', '8', '9', '×', '4', '5', '6', '−', '1', '2', '3', '+'] as const
function press(key: typeof keypad[number]): void {
  if (key === '×' || key === '−' || key === '+') operate(key)
  else digit(key)
}
</script>

<template>
  <UiModal :open="open" :label="t('calculator')" class="max-w-xs" @close="emit('close')">
    <div v-if="open" class="space-y-3 p-4 outline-none" tabindex="0" autofocus data-testid="calculator-dialog" @keydown="keydown" @paste="paste">
      <div class="flex items-center justify-between">
        <h2 class="text-lg font-semibold">{{ t('calculator') }}</h2>
        <button type="button" class="ui-button ui-button-icon ui-button-ghost" :aria-label="t('close')" @click="emit('close')"><UiIcon name="x-mark" /></button>
      </div>
      <div ref="tapeElement" class="h-28 overflow-y-auto rounded-lg border border-border bg-muted p-2 font-mono text-xs" data-testid="calculator-tape">
        <p v-if="!tape.length" class="grid h-full place-items-center text-muted-foreground">{{ t('calculatorTapeEmpty') }}</p>
        <div v-for="(row, index) in tape" :key="index" class="flex justify-between gap-6 py-0.5" :class="{ 'mt-0.5 border-t border-border pt-1 font-semibold': row.total }">
          <span class="w-4 text-muted-foreground">{{ row.sign }}</span><span class="tabular-nums">{{ row.value }}</span>
        </div>
      </div>
      <div class="flex items-center gap-1 rounded-lg border border-border px-3 py-1.5">
        <output class="min-w-0 flex-1 truncate text-right font-mono text-2xl tabular-nums" data-testid="calculator-display">{{ display }}</output>
        <button type="button" class="ui-button ui-button-icon ui-button-ghost size-7 min-h-0" aria-label="Copy result" @click="copy"><UiIcon name="clipboard-document" /></button>
        <button v-if="target" type="button" class="ui-button ui-button-icon ui-button-ghost size-7 min-h-0" aria-label="Place result in field" @click="place"><UiIcon name="arrow-down-tray" /></button>
      </div>
      <div class="grid grid-cols-4 gap-1.5">
        <button type="button" class="ui-button ui-button-outline col-span-2" @click="clear">{{ t('calculatorClear') }}</button>
        <button type="button" class="ui-button ui-button-outline" aria-label="Backspace" @click="backspace">⌫</button>
        <button type="button" class="ui-button ui-button-outline bg-muted" :class="{ 'ring-2 ring-blue-500': pending === '÷' }" @click="operate('÷')">÷</button>
        <button v-for="key in keypad" :key="key" type="button" class="ui-button ui-button-outline"
          :class="{ 'bg-muted': key === '×' || key === '−' || key === '+', 'ring-2 ring-blue-500': pending === key }"
          @click="press(key)">{{ key }}</button>
        <button type="button" class="ui-button ui-button-outline col-span-2" @click="digit('0')">0</button>
        <button type="button" class="ui-button ui-button-outline" @click="dot">.</button>
        <button type="button" class="ui-button bg-blue-600 text-white hover:bg-blue-700" @click="equals">=</button>
        <button v-if="mode === 'adding_machine'" type="button" class="ui-button col-span-4 bg-blue-600 text-white hover:bg-blue-700" data-testid="calculator-total" @click="equals">{{ t('calculatorTotal') }}</button>
      </div>
      <p class="text-center text-xs text-muted-foreground">{{ mode === 'adding_machine' ? t('calculatorAddingHint') : t('calculatorStandardHint') }}</p>
    </div>
  </UiModal>
</template>
