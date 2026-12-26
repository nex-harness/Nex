import { CloudOff } from 'lucide-react';

interface RunnerLabelProps {
  name: string;
  badgeClass: string;
  offline: boolean;
  badgeStyle: string;
  workspacePath?: string;
  groupKey?: string;
}

/** Show the same machine identity in the conversation header and project list. */
export function RunnerLabel({ name, badgeClass, offline, badgeStyle, workspacePath, groupKey }: RunnerLabelProps) {
  return (
    <span
      data-testid={groupKey ? `project-runner-badge-${groupKey}` : 'header-runner-badge'}
      data-runner-style={badgeStyle}
      title={workspacePath ? `${name}: ${workspacePath}` : name}
      className={`inline-flex max-w-[96px] shrink-0 items-center gap-1 rounded px-1.5 py-px text-[11.5px] font-medium leading-tight ${badgeClass}`}
    >
      {offline && (
        <CloudOff
          data-testid={groupKey ? `project-runner-offline-${groupKey}` : 'header-runner-offline'}
          className="size-3 shrink-0"
        />
      )}
      <span className="truncate">{name}</span>
    </span>
  );
}
