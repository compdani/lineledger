<script setup lang="ts">
import {
  ArrowLeftIcon, ArrowRightIcon, EllipsisHorizontalIcon, AdjustmentsHorizontalIcon, ArchiveBoxIcon, ArrowTrendingUpIcon, BellAlertIcon, BuildingOffice2Icon, ClockIcon, DocumentCheckIcon, EyeIcon, EyeSlashIcon, ListBulletIcon, QuestionMarkCircleIcon, RectangleStackIcon, ShoppingCartIcon, TableCellsIcon, ArrowDownLeftIcon, ArrowDownRightIcon, ArrowDownTrayIcon, ArrowPathIcon, ArrowRightStartOnRectangleIcon,
  ArrowUpTrayIcon, ArrowUpRightIcon, ArrowsRightLeftIcon, BanknotesIcon, Bars2Icon, Bars3Icon, BellIcon, BookmarkIcon, BookOpenIcon,
  BuildingLibraryIcon, BuildingStorefrontIcon, CalculatorIcon, CalendarDaysIcon, ChartBarIcon,
  ChartBarSquareIcon, ChevronDownIcon, ChevronLeftIcon, ChevronRightIcon, ChevronUpDownIcon,
  CheckIcon, ClipboardDocumentCheckIcon, ClipboardDocumentIcon, ClipboardDocumentListIcon, Cog6ToothIcon, CreditCardIcon,
  CubeIcon, CurrencyDollarIcon, DocumentDuplicateIcon, DocumentTextIcon, EnvelopeIcon, FolderIcon, FolderPlusIcon, GiftIcon, HomeIcon, IdentificationIcon,
  InboxArrowDownIcon, LifebuoyIcon, LightBulbIcon, MagnifyingGlassIcon, PaperClipIcon, PhotoIcon, PlusIcon,
  PrinterIcon, ReceiptPercentIcon, ReceiptRefundIcon, ScaleIcon, ShieldCheckIcon, SparklesIcon, TrashIcon, PencilIcon,
  UsersIcon, XMarkIcon,
} from '@heroicons/vue/24/outline'

defineProps<{ name: string }>()

const icons = {
  'arrow-left': ArrowLeftIcon, 'arrow-right': ArrowRightIcon, 'ellipsis-horizontal': EllipsisHorizontalIcon,
  'adjustments-horizontal': AdjustmentsHorizontalIcon, 'arrow-trending-up': ArrowTrendingUpIcon, 'bell-alert': BellAlertIcon,
  'book-open-text': BookOpenIcon, 'building-office-2': BuildingOffice2Icon, clock: ClockIcon, 'document-check': DocumentCheckIcon,
  eye: EyeIcon, 'eye-slash': EyeSlashIcon, 'list-bullet': ListBulletIcon, 'question-mark-circle': QuestionMarkCircleIcon,
  'rectangle-stack': RectangleStackIcon, 'shopping-cart': ShoppingCartIcon, 'table-cells': TableCellsIcon,
  'archive-box': ArchiveBoxIcon, 'arrow-down-left': ArrowDownLeftIcon, 'arrow-down-right': ArrowDownRightIcon, 'arrow-down-tray': ArrowDownTrayIcon,
  'arrow-path': ArrowPathIcon, 'arrow-right-start-on-rectangle': ArrowRightStartOnRectangleIcon,
  'arrow-up-right': ArrowUpRightIcon, 'arrow-up-tray': ArrowUpTrayIcon, 'arrows-right-left': ArrowsRightLeftIcon, banknotes: BanknotesIcon,
  'bars-2': Bars2Icon, 'bars-3': Bars3Icon, bell: BellIcon, bookmark: BookmarkIcon, 'book-open': BookOpenIcon,
  'building-library': BuildingLibraryIcon, 'building-storefront': BuildingStorefrontIcon,
  calculator: CalculatorIcon, 'calendar-days': CalendarDaysIcon, 'chart-bar': ChartBarIcon,
  'chart-bar-square': ChartBarSquareIcon, check: CheckIcon, 'chevron-down': ChevronDownIcon,
  'chevron-left': ChevronLeftIcon, 'chevron-right': ChevronRightIcon, 'chevrons-up-down': ChevronUpDownIcon,
  'clipboard-document-check': ClipboardDocumentCheckIcon, 'clipboard-document': ClipboardDocumentIcon, 'clipboard-document-list': ClipboardDocumentListIcon,
  cog: Cog6ToothIcon, 'credit-card': CreditCardIcon, cube: CubeIcon, 'currency-dollar': CurrencyDollarIcon, 'document-duplicate': DocumentDuplicateIcon,
  'document-text': DocumentTextIcon, envelope: EnvelopeIcon, folder: FolderIcon, 'folder-plus': FolderPlusIcon, gift: GiftIcon, home: HomeIcon,
  identification: IdentificationIcon, 'inbox-arrow-down': InboxArrowDownIcon, lifebuoy: LifebuoyIcon,
  'light-bulb': LightBulbIcon, 'magnifying-glass': MagnifyingGlassIcon, 'paper-clip': PaperClipIcon,
  photo: PhotoIcon, plus: PlusIcon, printer: PrinterIcon, 'receipt-percent': ReceiptPercentIcon,
  'receipt-refund': ReceiptRefundIcon, scale: ScaleIcon, 'shield-check': ShieldCheckIcon, sparkles: SparklesIcon,
  pencil: PencilIcon, trash: TrashIcon, users: UsersIcon, 'x-mark': XMarkIcon,
} as const
</script>

<template>
  <component :is="icons[name as keyof typeof icons] ?? 'span'" class="size-4 shrink-0" aria-hidden="true" :data-missing-icon="name in icons ? undefined : name" />
</template>
