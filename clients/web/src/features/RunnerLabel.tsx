import { CloudOff } from 'lucide-react';

interface RunnerLabelProps {
  name: string;
  swatch: string;
  offline: boolean;
  badgeStyle: string;
  workspacePath?: string;
  groupKey?: string;
}

/** Show the same machine identity in the conversation header and project list. */
export function RunnerLabel({ name, swatch, offline, badgeStyle, workspacePath, groupKey }: RunnerLabelProps) {
  return (
    <span
      data-testid={groupKey ? `project-runner-badge-${groupKey}` : 'header-runner-badge'}
      data-runner-style={badgeStyle}
      title={workspacePath ? `${name}: ${workspacePath}` : name}
      className="inline-flex max-w-[96px] shrink-0 items-center gap-1 text-[11.5px] font-normal leading-tight text-nex-helper"
    >
      {offline ? (
        <CloudOff
          data-testid={groupKey ? `project-runner-offline-${groupKey}` : 'header-runner-offline'}
          className="size-3 shrink-0 dark:text-foreground-subtlest/80"
        />
      ) : (
        <span
          data-testid={groupKey ? `project-runner-dot-${groupKey}` : 'header-runner-dot'}
          className={`size-1.5 shrink-0 rounded-full brightness-85 dark:brightness-100 ${swatch}`}
        />
      )}
      <span className="truncate">{name}</span>
    </span>
  );
}
