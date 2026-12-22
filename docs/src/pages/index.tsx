import type { ReactNode } from 'react';
import Link from '@docusaurus/Link';
import Layout from '@theme/Layout';
import Heading from '@theme/Heading';
import TerminalWindow from '@site/src/components/TerminalWindow';
import Run from '@site/src/components/Run';
import OnPrem from '@site/src/components/OnPrem';
import Lifecycle from '@site/src/components/Lifecycle';
import Tui from '@site/src/components/Tui';

import styles from './index.module.css';

function HomepageHeader() {
  return (
    <header className={styles.hero}>
      <div className="container">
        <div className={styles.heroText}>
          <Heading as="h1" className={styles.heroTitle}>
            Coding agents on your own hardware.
          </Heading>
          <p className={styles.heroSubtitle}>
            onctl gives each agent its own VM, on your Linux host or your Mac, and
            gives you back a pull request.
          </p>
          <div className={styles.ctaRow}>
            <Link className={styles.ctaPrimary} to="/docs/agent">
              Get started
            </Link>
            <Link className={styles.ctaSecondary} to="https://github.com/cdalar/onctl">
              View on GitHub
            </Link>
          </div>
          <div className={styles.trustBar}>
            <a href="https://github.com/cdalar/onctl/stargazers">
              <img
                src="https://img.shields.io/github/stars/cdalar/onctl?style=social"
                alt="GitHub stars"
                height={20}
              />
            </a>
            <Link to="https://github.com/cdalar/onctl/discussions">Discussions</Link>
            <Link to="https://github.com/cdalar/onctl/issues">Issues</Link>
          </div>
        </div>

        <div className={styles.heroTerminal}>
          <TerminalWindow
            title="~/onctl"
            showCursor
            lines={[
              { type: 'prompt', text: 'curl -fsSL https://onctl.sh/get.sh | bash' },
              { type: 'output', text: '# on a Mac; -p fc on a Linux host', dim: true },
              { type: 'prompt', text: 'onctl -p ac agent --repo acme/web --box login --task "Fix the login redirect"' },
              { type: 'output', text: 'Cloning acme/web on login...', dim: true },
              { type: 'output', text: 'Box:    login', dim: true },
              { type: 'output', text: 'Status: onctl -p ac agent status login [--wait]', dim: true },
              { type: 'prompt', text: 'onctl -p ac agent status login' },
              { type: 'output', text: 'Status:  done', dim: true },
              { type: 'output', text: 'PR:      https://github.com/acme/web/pull/7', dim: true },
            ]}
          />
        </div>
      </div>
    </header>
  );
}

export default function Home(): ReactNode {
  return (
    // No `title` prop -- Docusaurus's title formatter always appends
    // " | {siteConfig.title}" to a given title with no special case for
    // title === siteConfig.title, so passing "onctl" here would render
    // the tab title as "onctl | onctl". Omitting it falls back to
    // siteConfig.title alone, which is exactly what the homepage wants.
    <Layout description="Run coding agents on your own hardware, each in its own VM: Claude Code or OpenCode, on a Linux host or a Mac, with your own LLM and Git server if you want.">
      <HomepageHeader />
      <main>
        <Run />
        <OnPrem />
        <Tui />
        <Lifecycle />
      </main>
    </Layout>
  );
}
