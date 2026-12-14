import type { Message, Presentation } from './locale';

const wallets = new Map<string, Message>([
  ['funding', 'Funding wallet'],
  ['trading', 'Trading account'],
  ['spot', 'Spot wallet'],
  ['cross', 'Cross margin'],
  ['um', 'USDⓈ-M futures'],
  ['cm', 'COIN-M futures'],
  ['options', 'Options wallet'],
  ['portfolio', 'Portfolio margin'],
]);

export const wallet = (id: string, ui: Presentation) =>
  wallets.has(id) ? ui.t(wallets.get(id)!) : id;
