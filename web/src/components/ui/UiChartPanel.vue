<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { BarController, BarElement, CategoryScale, Chart, Legend, LinearScale, Tooltip, type ChartConfiguration } from 'chart.js'
import UiEmptyState from './UiEmptyState.vue'
import UiIcon from './UiIcon.vue'
import UiNotice from './UiNotice.vue'

Chart.register(BarController, BarElement, CategoryScale, Legend, LinearScale, Tooltip)

interface Series {
  label: string
  cents: number[]
  color: string | string[]
}

const props = defineProps<{ title: string; period: string; currency: string; labels: string[]; series: Series[] }>()
const canvas = ref<HTMLCanvasElement | null>(null)
const exportError = ref('')
const exporting = ref(false)
let chart: Chart<'bar'> | undefined
let themeObserver: MutationObserver | undefined

function config(dark: boolean, exporting = false): ChartConfiguration<'bar'> {
  const text = dark ? '#cbd5e1' : '#334155'
  const grid = dark ? 'rgba(255,255,255,.10)' : 'rgba(15,23,42,.10)'
  const multi = props.series.length > 1
  const format = new Intl.NumberFormat('en-US', { style: 'currency', currency: props.currency || 'USD' })
  const axis = new Intl.NumberFormat('en-US', { style: 'currency', currency: props.currency || 'USD', notation: 'compact', maximumFractionDigits: 1 })

  return {
    type: 'bar',
    data: {
      labels: props.labels,
      datasets: props.series.map((series) => ({
        label: series.label, data: series.cents.map((cents) => cents / 100),
        backgroundColor: series.color, borderRadius: 4, maxBarThickness: 72,
      })),
    },
    options: {
      responsive: !exporting,
      maintainAspectRatio: false,
      animation: false,
      devicePixelRatio: exporting ? 2 : undefined,
      plugins: {
        legend: { display: multi, labels: { color: text, usePointStyle: true, boxWidth: 8 } },
        tooltip: { callbacks: { label: (item) => ` ${multi ? item.dataset.label + ': ' : ''}${format.format(item.parsed.y ?? 0)}` } },
      },
      scales: {
        x: { ticks: { color: text }, grid: { display: false } },
        y: { beginAtZero: true, ticks: { color: text, callback: (value) => axis.format(Number(value)) }, grid: { color: grid } },
      },
    },
  }
}

function draw(): void {
  const node = canvas.value
  if (!node || !node.getContext('2d')) return
  chart?.destroy()
  chart = new Chart(node, config(document.documentElement.dataset.theme === 'dark'))
  if (!themeObserver) {
    themeObserver = new MutationObserver(draw)
    themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
  }
}

watch([canvas, () => props.series, () => props.labels, () => props.currency], draw, { flush: 'post' })
onBeforeUnmount(() => {
  chart?.destroy()
  themeObserver?.disconnect()
})

function capture(): string {
  const node = document.createElement('canvas')
  node.width = 1100
  node.height = 620
  const copy = new Chart(node, {
    ...config(false, true),
    plugins: [{
      id: 'white-export',
      beforeDraw({ ctx, width, height }) {
        ctx.save()
        ctx.fillStyle = '#fff'
        ctx.fillRect(0, 0, width, height)
        ctx.restore()
      },
    }],
  })
  try {
    return copy.toBase64Image()
  } finally {
    copy.destroy()
  }
}

function download(url: string, extension: string): void {
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = `${props.title.toLowerCase().replaceAll(/[^a-z0-9]+/g, '-')}.${extension}`
  anchor.click()
}

async function exportChart(kind: 'png' | 'pdf' | 'print'): Promise<void> {
  exportError.value = ''
  exporting.value = true
  try {
    const image = capture()
    if (kind === 'png') {
      download(image, 'png')
    } else if (kind === 'print') {
      const printWindow = window.open('', '_blank', 'popup')
      if (!printWindow) throw new Error('Print window blocked')
      printWindow.opener = null
      const doc = printWindow.document
      doc.title = props.title
      const title = doc.createElement('h1')
      title.textContent = props.title
      const period = doc.createElement('p')
      period.textContent = props.period
      const chartImage = doc.createElement('img')
      chartImage.style.maxWidth = '100%'
      chartImage.alt = props.title
      chartImage.addEventListener('load', () => printWindow.print(), { once: true })
      printWindow.addEventListener('afterprint', () => printWindow.close(), { once: true })
      doc.body.append(title, period, chartImage)
      chartImage.src = image
    } else {
      const { PDFDocument, StandardFonts } = await import('pdf-lib')
      const pdf = await PDFDocument.create()
      const page = pdf.addPage([792, 612])
      const font = await pdf.embedFont(StandardFonts.Helvetica)
      page.drawText(props.title, { x: 36, y: 558, size: 18, font })
      page.drawText(props.period, { x: 36, y: 536, size: 11, font })
      const embedded = await pdf.embedPng(image)
      page.drawImage(embedded, { x: 36, y: 104, ...embedded.scaleToFit(720, 408) })
      const blob = new Blob([await pdf.save({ useObjectStreams: false }) as Uint8Array<ArrayBuffer>], { type: 'application/pdf' })
      const url = URL.createObjectURL(blob)
      download(url, 'pdf')
      setTimeout(() => URL.revokeObjectURL(url), 1000)
    }
  } catch {
    exportError.value = 'Could not export the chart.'
  } finally {
    exporting.value = false
  }
}
</script>

<template>
  <section class="ui-card min-w-0" :aria-label="title">
    <header class="flex items-center gap-2 px-5 py-4">
      <UiIcon name="chart-bar" class="size-5 text-muted-foreground" />
      <div><h2 class="font-medium">{{ title }}</h2><p class="text-xs text-muted-foreground">{{ period }}</p></div>
    </header>
    <div class="border-t border-border px-5 pt-4 pb-5">
      <template v-if="series.length">
        <div class="relative h-72 sm:h-80">
          <canvas ref="canvas" role="img" :aria-label="title" />
        </div>
        <details class="sr-only focus-within:not-sr-only">
          <summary class="text-sm">Chart data</summary>
          <table class="ui-table">
            <thead><tr><th scope="col">Period or category</th><th v-for="item in series" :key="item.label" scope="col">{{ item.label }}</th></tr></thead>
            <tbody><tr v-for="(label, index) in labels" :key="label">
              <th scope="row">{{ label }}</th><td v-for="item in series" :key="item.label">{{ new Intl.NumberFormat('en-US', { style: 'currency', currency: currency || 'USD' }).format((item.cents[index] ?? 0) / 100) }}</td>
            </tr></tbody>
          </table>
        </details>
        <div class="mt-4 flex flex-wrap justify-end gap-2">
          <button type="button" class="ui-button ui-button-sm ui-button-ghost" :disabled="exporting" data-testid="chart-png" @click="exportChart('png')"><UiIcon name="photo" />PNG</button>
          <button type="button" class="ui-button ui-button-sm ui-button-ghost" :disabled="exporting" data-testid="chart-pdf" @click="exportChart('pdf')"><UiIcon name="arrow-down-tray" />PDF</button>
          <button type="button" class="ui-button ui-button-sm ui-button-ghost" :disabled="exporting" data-testid="chart-print" @click="exportChart('print')"><UiIcon name="printer" />Print</button>
        </div>
        <UiNotice v-if="exportError" kind="error" :message="exportError" />
      </template>
      <UiEmptyState v-else>No data to chart for this period.</UiEmptyState>
    </div>
  </section>
</template>
