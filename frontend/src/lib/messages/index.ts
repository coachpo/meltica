import { common } from './common';
import { connections } from './connections';
import { controls } from './controls';
import { library } from './library';
import { instances } from './instances';
import { markets } from './markets';
import { timeline } from './timeline';
import { lab } from './lab';
import { transfers } from './transfers';
import { problems } from './problems';
import { sources } from './sources';

export const zh = {
  ...common,
  ...connections,
  ...controls,
  ...library,
  ...instances,
  ...markets,
  ...timeline,
  ...lab,
  ...transfers,
  ...problems,
  ...sources,
} as const;

export type Message = keyof typeof zh;
