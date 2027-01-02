import type { ReactNode } from 'react';
import Link from '@docusaurus/Link';
import Layout from '@theme/Layout';
import Heading from '@theme/Heading';
import TerminalWindow from '@site/src/components/TerminalWindow';
import Sandbox from '@site/src/components/Sandbox';
import Run from '@site/src/components/Run';
import OnPrem from '@site/src/components/OnPrem';
import Tui from '@site/src/components/Tui';

import styles from './index.module.css';

function HomepageHeader() {
  return (
    <header className={styles.hero}>
      <div className="container">
        <div className={styles.heroText}>
          <Heading as="h1" className={styles.heroTitle}>
            A sandbox for coding agents.
          </Heading>
          <p className={styles.heroSubtitle}>
            onctl runs each agent in a microVM of its own, on your Linux host or your Mac.
            Behind its proxy the agent reaches only its repository and its LLM, holds no
            credentials, and ends in a pull request.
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
              { type: 'prompt', text: 'export ONCTL_CLOUD=fc ONCTL_EGRESS=proxy' },
              { type: 'prompt', text: 'onctl board add --repo acme/web "Fix the login redirect"' },
              { type: 'output', text: 'Added #1 on acme/web. onctl board start 1 starts it.', dim: true },
              { type: 'prompt', text: 'onctl board start 1' },
              { type: 'output', text: 'Starting #1 on a new box, web-fix-login (LLM: Anthropic).', dim: true },
              { type: 'output', text: '# now try to get out of the box', dim: true },
              { type: 'prompt', text: "onctl ssh web-fix-login -- 'curl -sS https://example.com'" },
              { type: 'output', text: 'curl: (56) CONNECT tunnel failed, response 403', dim: true },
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
    <Layout description="A sandbox for coding agents: each in a microVM of its own on your Linux host or Mac, behind a proxy that lets it reach only its repository and its LLM, and keeps the credentials out of it.">
      <HomepageHeader />
      <main>
        <Sandbox />
        <Run />
        <Tui />
        <OnPrem />
      </main>
    </Layout>
  );
}
