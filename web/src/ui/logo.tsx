import { type ReactNode, useState } from 'react'
import { cn } from '@/lib/cn'
import type { Logo } from '@/lib/site'

/**
 * A logo at most as large as className allows, never a broken picture: otherwise
 * stands in for one that does not load. A white logo gets a dark ground on light
 * pages and a dark one a light ground on dark pages; bare leaves that out. alt is
 * empty where the name stands beside it.
 */
export function LogoImage({ logo: l, alt, className, bare, otherwise = null }: { logo: Logo; alt: string; className?: string; bare?: boolean; otherwise?: ReactNode }) {
  const [broken, setBroken] = useState('')
  if (broken === l.url) return otherwise
  const ground = !bare && l.backdrop && cn('rounded-lg p-1.5', l.backdrop === 'light' ? 'dark:bg-white' : 'bg-[#1b2b2c] dark:bg-transparent')
  return <img src={l.url} alt={alt} width={l.width} height={l.height} onError={() => setBroken(l.url)} className={cn('h-auto w-auto object-contain', ground, className)} />
}
