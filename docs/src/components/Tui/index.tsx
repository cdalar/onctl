import type { ReactNode } from 'react';
import Heading from '@theme/Heading';
import TerminalWindow from '@site/src/components/TerminalWindow';
import styles from './styles.module.css';

// The Board, shown rather than described: the screenshot is the real view
// (cmd/tuiboard.go) rendered against sample tasks, so the columns, states
// and colours are what the command draws.
export default function Tui(): ReactNode {
  return (
    <section className={styles.section}>
      <div className="container">
        <div className={styles.text}>
          <Heading as="h2" id="board">See which ones need you</Heading>
          <p>
            Bare <code>onctl</code> opens a terminal UI with your repos, your VMs and a Board of
            tasks. <code>n</code> adds a task, <code>enter</code> starts an agent on it or takes
            you back to the one at work, and <code>o</code> opens its pull request.{' '}
            <a href="/play/">Try it in your browser</a>.
          </p>
        </div>
        <div className={styles.screenshot}>
          <TerminalWindow title="onctl">
            <img
              src="/img/board.png"
              alt="onctl's Board: a table of tasks with their repository, state (working, waiting for you, paused, todo), box and pull request"
              width={2064}
              height={416}
              loading="lazy"
            />
          </TerminalWindow>
        </div>
      </div>
    </section>
  );
}
