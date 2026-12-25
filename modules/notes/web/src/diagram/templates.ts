import type { DiagramIR } from './types'

export interface DiagramTemplate {
  id: string
  title: string
  hint: string
  category: 'flowchart' | 'architecture' | 'swimlane' | 'er'
  ir: DiagramIR
}

export const DIAGRAM_TEMPLATES: DiagramTemplate[] = [
  {
    id: 'flowchart-standard',
    title: '标准业务流程图',
    hint: '开始 → 处理 → 条件分支 → 结束',
    category: 'flowchart',
    ir: {
      title: '标准业务流程图',
      direction: 'LR',
      nodes: [
        { id: 'start', label: '发起申请', kind: 'flow-start', palette: 'green' },
        { id: 'check', label: '校验参数与权限', kind: 'flow-process', palette: 'blue' },
        { id: 'judge', label: '是否需要复审？', kind: 'flow-decision', palette: 'amber' },
        { id: 'review', label: '人工复核审批', kind: 'flow-process', palette: 'purple' },
        { id: 'exec', label: '执行业务逻辑', kind: 'flow-process', palette: 'blue' },
        { id: 'done', label: '完成并通知', kind: 'flow-start', palette: 'teal' },
      ],
      edges: [
        { source: 'start', target: 'check' },
        { source: 'check', target: 'judge' },
        { source: 'judge', target: 'review', label: '是' },
        { source: 'judge', target: 'exec', label: '否' },
        { source: 'review', target: 'exec', label: '通过' },
        { source: 'exec', target: 'done' },
      ],
    },
  },
  {
    id: 'arch-microservice',
    title: '微服务系统架构图',
    hint: '客户端 → 网关 → 服务分组 → DB/缓存/MQ',
    category: 'architecture',
    ir: {
      title: '微服务系统架构图',
      direction: 'LR',
      groups: [
        { id: 'g-core', label: '核心业务服务集群', kind: 'group-box', palette: 'blue', dashed: true },
        { id: 'g-data', label: '数据与中间件层', kind: 'group-box', palette: 'green', dashed: true },
      ],
      nodes: [
        { id: 'client', label: 'Web / App 客户端', subtitle: 'HTTPS / WSS', kind: 'arch-node', icon: 'browser', palette: 'blue' },
        { id: 'gw', label: 'API 网关', subtitle: '鉴权 · 限流 · 路由', kind: 'arch-node', icon: 'gateway', palette: 'purple' },
        { id: 'svc-order', label: '订单服务', subtitle: 'Order Service', kind: 'arch-node', icon: 'service', palette: 'blue', groupId: 'g-core' },
        { id: 'svc-pay', label: '支付服务', subtitle: 'Payment Service', kind: 'arch-node', icon: 'service', palette: 'teal', groupId: 'g-core' },
        { id: 'db', label: 'PostgreSQL', subtitle: '主从高可用', kind: 'arch-node', icon: 'db', palette: 'green', groupId: 'g-data' },
        { id: 'redis', label: 'Redis 缓存', subtitle: '热点数据 / 分布式锁', kind: 'arch-node', icon: 'cache', palette: 'rose', groupId: 'g-data' },
        { id: 'mq', label: '消息队列 MQ', subtitle: '异步事件解耦', kind: 'arch-node', icon: 'mq', palette: 'amber', groupId: 'g-data' },
      ],
      edges: [
        { source: 'client', target: 'gw', label: 'HTTPS' },
        { source: 'gw', target: 'svc-order' },
        { source: 'gw', target: 'svc-pay' },
        { source: 'svc-order', target: 'db', label: '读写' },
        { source: 'svc-order', target: 'redis', label: '缓存' },
        { source: 'svc-order', target: 'mq', label: '事件', dashed: true },
        { source: 'svc-pay', target: 'db' },
        { source: 'svc-pay', target: 'mq', dashed: true },
      ],
    },
  },
  {
    id: 'arch-layered',
    title: '分层技术架构图',
    hint: '接入层 / 应用服务层 / 基础设施层',
    category: 'architecture',
    ir: {
      title: '分层技术架构图',
      direction: 'TB',
      groups: [
        { id: 'l1', label: '接入与边缘层', kind: 'group-box', palette: 'purple', dashed: true },
        { id: 'l2', label: '应用服务层', kind: 'group-box', palette: 'blue', dashed: true },
        { id: 'l3', label: '存储与基础设施层', kind: 'group-box', palette: 'teal', dashed: true },
      ],
      nodes: [
        { id: 'cdn', label: 'CDN 加速', subtitle: '静态资源分发', kind: 'arch-node', icon: 'cdn', palette: 'teal', groupId: 'l1' },
        { id: 'lb', label: '负载均衡 LB', subtitle: 'TLS 终结', kind: 'arch-node', icon: 'lb', palette: 'purple', groupId: 'l1' },
        { id: 'api', label: '业务 API 集群', subtitle: 'Go / Node', kind: 'arch-node', icon: 'service', palette: 'blue', groupId: 'l2' },
        { id: 'worker', label: '后台异步 Worker', subtitle: '定时/队列消费', kind: 'arch-node', icon: 'worker', palette: 'teal', groupId: 'l2' },
        { id: 'db', label: '关系数据库', subtitle: '持久化存储', kind: 'arch-node', icon: 'db', palette: 'green', groupId: 'l3' },
        { id: 'oss', label: '对象存储 OSS', subtitle: '文件与备份', kind: 'arch-node', icon: 'oss', palette: 'amber', groupId: 'l3' },
      ],
      edges: [
        { source: 'cdn', target: 'oss', dashed: true },
        { source: 'lb', target: 'api' },
        { source: 'api', target: 'db' },
        { source: 'api', target: 'worker', dashed: true },
        { source: 'worker', target: 'db' },
        { source: 'worker', target: 'oss' },
      ],
    },
  },
  {
    id: 'swimlane-collab',
    title: '跨职能泳道协作图',
    hint: '客户端 / 服务端 / 审核系统三泳道',
    category: 'swimlane',
    ir: {
      title: '跨职能泳道协作图',
      direction: 'TB',
      groups: [
        { id: 'lane-user', label: '客户端', kind: 'swimlane', palette: 'blue' },
        { id: 'lane-srv', label: '业务服务端', kind: 'swimlane', palette: 'teal' },
        { id: 'lane-risk', label: '风控与通知', kind: 'swimlane', palette: 'purple' },
      ],
      nodes: [
        { id: 'u1', label: '提交订单', kind: 'flow-start', palette: 'green', groupId: 'lane-user' },
        { id: 's1', label: '创建待支付单', kind: 'flow-process', palette: 'blue', groupId: 'lane-srv' },
        { id: 'r1', label: '风控规则评估', kind: 'flow-decision', palette: 'amber', groupId: 'lane-risk' },
        { id: 's2', label: '扣减库存并确认', kind: 'flow-process', palette: 'blue', groupId: 'lane-srv' },
        { id: 'u2', label: '展示下单成功', kind: 'flow-start', palette: 'teal', groupId: 'lane-user' },
      ],
      edges: [
        { source: 'u1', target: 's1' },
        { source: 's1', target: 'r1' },
        { source: 'r1', target: 's2', label: '放行' },
        { source: 's2', target: 'u2' },
      ],
    },
  },
  {
    id: 'er-commerce',
    title: '数据库 ER 关系图',
    hint: 'users / orders / order_items 实体与外键关系',
    category: 'er',
    ir: {
      title: '数据库 ER 关系图',
      direction: 'LR',
      nodes: [
        {
          id: 'users',
          label: 'users',
          kind: 'er-table',
          palette: 'blue',
          fields: [
            { name: 'id', type: 'bigint', pk: true },
            { name: 'email', type: 'varchar' },
            { name: 'nickname', type: 'varchar' },
            { name: 'created_at', type: 'timestamp' },
          ],
        },
        {
          id: 'orders',
          label: 'orders',
          kind: 'er-table',
          palette: 'teal',
          fields: [
            { name: 'id', type: 'bigint', pk: true },
            { name: 'user_id', type: 'bigint', fk: true },
            { name: 'status', type: 'varchar' },
            { name: 'total_cents', type: 'int' },
          ],
        },
        {
          id: 'order_items',
          label: 'order_items',
          kind: 'er-table',
          palette: 'purple',
          fields: [
            { name: 'id', type: 'bigint', pk: true },
            { name: 'order_id', type: 'bigint', fk: true },
            { name: 'sku_id', type: 'varchar' },
            { name: 'quantity', type: 'int' },
          ],
        },
      ],
      edges: [
        { source: 'users', target: 'orders', label: '1 : N 下单' },
        { source: 'orders', target: 'order_items', label: '1 : N 明细' },
      ],
    },
  },
]

export const MERMAID_TEMPLATES: { id: string; label: string; code: string }[] = [
  {
    id: 'flowchart',
    label: '流程图',
    code: `flowchart LR
    A(["开始"]) --> B["接收请求"]
    B --> C{"校验是否通过?"}
    C -->|"通过"| D["执行业务处理"]
    C -->|"拒绝"| E["返回错误码"]
    D --> F(["完成"])`,
  },
  {
    id: 'sequence',
    label: '时序图',
    code: `sequenceDiagram
    participant C as 客户端
    participant G as API 网关
    participant S as 业务服务
    participant D as 数据库
    C->>G: POST /api/orders
    G->>S: 鉴权并转发
    S->>D: 写入订单记录
    D-->>S: 返回订单 ID
    S-->>C: 201 Created`,
  },
  {
    id: 'er',
    label: 'ER 关系图',
    code: `erDiagram
    USERS ||--o{ ORDERS : "places"
    ORDERS ||--|{ ORDER_ITEMS : "contains"
    USERS {
        bigint id PK
        varchar email
        varchar name
    }
    ORDERS {
        bigint id PK
        bigint user_id FK
        varchar status
    }`,
  },
  {
    id: 'state',
    label: '状态机',
    code: `stateDiagram-v2
    [*] --> 待支付
    待支付 --> 已支付 : 支付成功
    待支付 --> 已取消 : 超时关闭
    已支付 --> 已发货 : 仓库出库
    已发货 --> 已完成 : 确认收货
    已完成 --> [*]`,
  },
  {
    id: 'mindmap',
    label: '思维导图',
    code: `mindmap
  root(("系统设计"))
    高可用
      多活容灾
      限流熔断
    高性能
      多级缓存
      异步削峰
    可观测
      指标监控
      链路追踪`,
  },
]
