<script setup lang="ts">
import { Container } from '@lucide/vue'
import type { Workload } from './workload'

defineProps<{item:Workload; namespace:string; pod:boolean}>()
</script>

<template>
  <dl>
    <dt>Namespace</dt><dd>{{ namespace }}</dd>
    <dt>UID</dt><dd>{{ item.uid }}</dd>
    <template v-if="item.owner"><dt>所属资源</dt><dd>{{ item.owner }}</dd></template>
    <template v-if="item.reason"><dt>状态原因</dt><dd>{{ item.reason }}</dd></template>
  </dl>
  <h3>{{ pod ? '容器' : '容器模板' }} ({{ item.containers.length }})</h3>
  <section v-for="c in item.containers" :key="c.name" class="workload-container">
    <div>
      <strong><Container :size="16" aria-hidden="true" />{{ c.name }}</strong>
      <span v-if="c.init" class="badge">初始化容器</span>
      <template v-if="pod">
        <span v-if="c.state">{{ c.state }}</span>
        <span class="badge" :class="{success:c.ready}">{{ c.ready ? '已就绪' : '未就绪' }}</span>
        <span>重启 {{ c.restarts }} 次</span>
      </template>
    </div>
    <dl>
      <dt>期望镜像</dt><dd>{{ c.image }}</dd>
      <template v-if="pod">
        <dt>实际镜像 ID</dt><dd>{{ c.image_id || '暂无' }}</dd>
        <template v-if="c.last_reason || c.restarts">
          <dt>上次终止原因</dt><dd>{{ c.last_reason || '暂无' }}</dd>
        </template>
      </template>
    </dl>
  </section>
</template>
