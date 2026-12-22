// A minimal Go-RED extension without any dependency: one node type "upper"
// that turns msg.payload into upper case. Protocol: docs/EXTENSIONS.md.
const send = (message) => process.stdout.write(JSON.stringify(message) + '\n');
const nodes = new Map();

require('node:readline')
  .createInterface({ input: process.stdin })
  .on('line', (line) => {
    const m = JSON.parse(line);
    switch (m.type) {
      case 'init':
        send({
          type: 'hello',
          protocol: 1,
          nodes: [
            {
              type: 'upper',
              name: 'Upper case',
              description: 'Turns msg.payload into upper case',
              category: 'function',
              icon: 'type',
              inputs: [{ name: 'Input' }],
              outputs: [{ name: 'Output' }],
              configSchema: {
                properties: { suffix: { type: 'string', label: 'Suffix', widget: 'text', order: 1, default: '' } },
              },
              help: 'Turns `msg.payload` into upper case and appends the suffix.',
            },
          ],
        });
        break;
      case 'open':
        nodes.set(m.node, m.config || {});
        break;
      case 'input':
        if (typeof m.msg.payload !== 'string') {
          send({ type: 'done', node: m.node, seq: m.seq, error: 'payload must be a string' });
          break;
        }
        m.msg.payload = m.msg.payload.toUpperCase() + (nodes.get(m.node).suffix || '');
        send({ type: 'send', node: m.node, msg: m.msg });
        send({ type: 'done', node: m.node, seq: m.seq });
        break;
      case 'close':
        nodes.delete(m.node);
        send({ type: 'closed', node: m.node });
        break;
    }
  })
  .on('close', () => process.exit(0));
