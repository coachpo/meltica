import type { Message, Presentation } from '@/lib/locale';
import type { TransferProfile, TransferIntent, TransferReview } from '@/lib/types';
import { sameAccount } from '@/lib/transfer-evidence';
import type { FieldErrors } from '@/components/fields';

const modes = new Map<string, Message>([
  ['separate', 'Separate accounts'],
  ['spot', 'Spot mode'],
  ['futures', 'Futures mode'],
  ['multi_currency', 'Multi-currency margin'],
  ['portfolio', 'Portfolio margin'],
  ['portfolio_pro', 'Portfolio margin Pro'],
  ['subaccount', 'Sub-account'],
  ['unknown', 'Unknown'],
]);
export const mode = (id: string, ui: Presentation) => (modes.has(id) ? ui.t(modes.get(id)!) : id);
export const eligible = (p: TransferProfile) =>
  ['granted', 'conditional'].includes(p.transferPermission) && p.routes.length > 0;

export function instruction(p: TransferProfile, input: Omit<TransferIntent, 'provider'>) {
  const { from, to } = input;
  const asset = input.asset.trim().toUpperCase();
  const amount = input.amount.trim();
  const errors: FieldErrors = {};
  if (!from || !p.routes.some((r) => r.from === from))
    errors.from = 'Choose a supported source wallet.';
  if (!to || !p.routes.some((r) => r.from === from && r.to === to))
    errors.to = 'Choose a direct destination.';
  if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,31}$/.test(input.asset.trim()))
    errors.asset = 'Enter a valid exchange asset code.';
  if (!/^\d{1,40}(\.\d{1,36})?$/.test(amount) || !/[1-9]/.test(amount))
    errors.amount = 'Enter a positive plain decimal, up to 36 fractional digits.';
  return { errors, intent: { provider: p.provider, asset, amount, from, to } };
}

export function unchanged(profile: TransferProfile, review: TransferReview) {
  return (
    eligible(profile) &&
    sameAccount(profile, review) &&
    profile.routes.some((r) => r.from === review.from && r.to === review.to)
  );
}
