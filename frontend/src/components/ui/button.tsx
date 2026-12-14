'use client';
import { useHydrated } from '@/lib/hooks/use-hydrated';
import type { ComponentProps } from 'react';
import { Slot } from '@radix-ui/react-slot';
import { cva, type VariantProps } from 'class-variance-authority';

const buttonVariants = cva('btn', {
  variants: {
    variant: {
      default: 'btn--primary',
      outline: 'btn--secondary',
      destructive: 'btn--destructive',
      ghost: 'btn--ghost',
      link: 'btn--link',
    },
    size: { default: null, sm: 'btn--sm', icon: 'btn--icon' },
  },
  defaultVariants: { variant: 'default', size: 'default' },
});

function Button({
  asChild = false,
  type,
  className,
  variant,
  size,
  ...props
}: ComponentProps<'button'> & VariantProps<typeof buttonVariants> & { asChild?: boolean }) {
  const ready = useHydrated();
  const Comp = asChild ? Slot : 'button';
  return (
    <Comp
      data-slot="button"
      type={asChild ? undefined : (type ?? 'button')}
      className={buttonVariants({ variant, size, className })}
      {...props}
      disabled={asChild ? props.disabled : !ready || props.disabled}
    />
  );
}

export { Button, buttonVariants };
