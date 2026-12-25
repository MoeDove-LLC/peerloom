import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/cn'
import { useSite, useSiteLogo } from '@/lib/site'
import { PRODUCT } from '@/lib/title'
import { LogoImage } from '@/ui/logo'

/** The mark with the name of the exchange. The name of the platform stands below it. */
export function Brand({ className }: { className?: string }) {
  const site = useSite()
  return (
    <span className={cn('flex min-w-0 items-center gap-2.5 text-base font-semibold', className)}>
      <img src="/mark.svg" alt="" className="size-8 shrink-0" />
      <span className="min-w-0 leading-tight"><span className="line-clamp-2 break-words">{site}</span>{site !== PRODUCT && <span className="block text-xs font-normal text-muted">{PRODUCT}</span>}</span>
    </span>
  )
}

/** For the pages that visitors see: the logo of the exchange where there is one, and its name otherwise. */
export function SiteBrand({ className, size }: { className?: string; /** The largest height and width of the logo. */ size: string }) {
  const logo = useSiteLogo()
  const site = useSite()
  const name = <Brand className={className} />
  return logo ? <LogoImage logo={logo} alt={site} className={size} otherwise={name} /> : name
}

/** Changes to the other language. */
export function LanguageButton({ className }: { className?: string }) {
  const { i18n } = useTranslation()
  const other = i18n.language === 'zh' ? 'en' : 'zh'
  return <button type="button" className={cn('cursor-pointer whitespace-nowrap rounded-lg px-2 py-1.5 text-muted hover:bg-raised hover:text-ink', className)} lang={other === 'zh' ? 'zh-CN' : 'en'} onClick={() => void i18n.changeLanguage(other)}>{other === 'zh' ? '中文' : 'English'}</button>
}

/** Stands above the pages people see before they are signed in. */
export const DoorHead = ({ className }: { className?: string }) => <div className={cn('flex items-center justify-between gap-4', className)}><SiteBrand size="max-h-30 max-w-[70%]" /><LanguageButton className="-mr-2" /></div>
