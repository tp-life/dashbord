/**
 * Registers Dashbord's built-in AI (ctx.ai.complete) as a zero-config
 * AssistantProvider inside Qiaomu Cover Design.
 */

import type { DashbordPluginContext } from '../../../../sdk/dashbord-plugin-sdk';
import type { AssistantProvider } from '../original/ops';
import { planTurn } from '../original/planner';

export function createDashbordAssistant(
  ctx: DashbordPluginContext,
  getImageReady: () => boolean,
  isZh: () => boolean,
): AssistantProvider | null {
  if (!ctx.ai || typeof ctx.ai.complete !== 'function') {
    return null;
  }

  return {
    id: 'dashbord-ai',
    name: isZh() ? 'Dashbord AI（面板内置）' : 'Dashbord AI (Host)',
    run: async (input) => {
      const complete = async (
        system: string,
        history: { role: 'user' | 'assistant'; text: string }[],
        user: string,
      ): Promise<string> => {
        const histText = history
          .slice(-6)
          .map((m) => `${m.role === 'user' ? '用户' : '助手'}：${m.text}`)
          .join('\n\n');
        const prompt = histText ? `${histText}\n\n用户：${user}` : user;
        const res = await ctx.ai!.complete({
          system,
          prompt,
          maxTokens: 4000,
        });
        return res.text;
      };
      return planTurn(complete, input, getImageReady());
    },
  };
}
