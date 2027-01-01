import type { ReactNode } from 'react';
import Heading from '@theme/Heading';
import TerminalWindow from '@site/src/components/TerminalWindow';
import styles from './styles.module.css';

export default function Lifecycle(): ReactNode {
  return (
    <section className={styles.section}>
      <div className="container">
        <div className={styles.grid}>
          <div className={styles.text}>
            <Heading as="h2" id="lifecycle">The whole lifecycle</Heading>
            <p>
              Create, connect, check on it, tear it down -- four verbs, regardless of
              which of the six backends is on the other end.
            </p>
          </div>
          <div className={styles.terminal}>
            <TerminalWindow
              title="~/onctl"
              lines={[
                { type: 'prompt', text: 'onctl create -n my-box -p fc' },
                { type: 'output', text: 'Server IP: 172.16.0.2', dim: true },
                { type: 'prompt', text: 'onctl ssh my-box' },
                { type: 'output', text: 'root@my-box:~#', dim: true },
                { type: 'prompt', text: 'onctl ls' },
                { type: 'output', text: 'CLOUD  NAME    PUBLIC IP     STATE', dim: true },
                { type: 'output', text: 'fc     my-box  172.16.0.2    running', dim: true },
                { type: 'prompt', text: 'onctl destroy my-box' },
                { type: 'output', text: 'my-box destroyed.', dim: true },
              ]}
            />
          </div>
        </div>
      </div>
    </section>
  );
}
