<script setup lang="ts">
import BrandLogo from '@/components/common/BrandLogo.vue'
import ThemeToggle from '@/components/common/ThemeToggle.vue'

/** Centred 420px card for setup / login screens, with optional step dots. */
defineProps<{
  steps?: string[]
  /** 0-based */
  current?: number
}>()
</script>

<template>
  <div class="sy-auth">
    <div class="sy-auth-theme">
      <ThemeToggle compact />
    </div>
    <main class="sy-auth-main">
      <div class="sy-auth-brand">
        <BrandLogo :size="28" />
      </div>
      <ol v-if="steps?.length" class="sy-auth-steps" aria-label="步骤">
        <li
          v-for="(s, i) in steps"
          :key="s"
          :class="{ 'sy-auth-step--on': i === (current ?? 0), 'sy-auth-step--done': i < (current ?? 0) }"
          :aria-current="i === (current ?? 0) ? 'step' : undefined"
        >
          <span class="sy-auth-num">{{ i + 1 }}</span>{{ s }}
        </li>
      </ol>
      <div class="sy-auth-card">
        <slot />
      </div>
      <div v-if="$slots.footer" class="sy-auth-foot text-caption">
        <slot name="footer" />
      </div>
    </main>
  </div>
</template>

<style scoped>
.sy-auth {
  position: relative;
  min-height: 100vh;
  min-height: 100dvh;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 48px 16px;
  background:
    radial-gradient(ellipse 80% 50% at 50% -10%, var(--sy-accent-soft), transparent 70%),
    var(--sy-bg);
}
.sy-auth-theme {
  position: absolute;
  top: 16px;
  right: 16px;
}
.sy-auth-main {
  width: 100%;
  max-width: 420px;
}
.sy-auth-brand {
  display: flex;
  justify-content: center;
  margin-bottom: 24px;
}
.sy-auth-steps {
  display: flex;
  justify-content: center;
  gap: 16px;
  margin: 0 0 16px;
  padding: 0;
  list-style: none;
  font-size: 13px;
  color: var(--sy-faint);
}
.sy-auth-steps li {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.sy-auth-num {
  display: inline-grid;
  place-items: center;
  width: 20px;
  height: 20px;
  border-radius: 999px;
  border: 1.5px solid var(--sy-line-strong);
  font-size: 11px;
  font-weight: 600;
}
.sy-auth-step--on {
  color: var(--sy-fg);
  font-weight: 500;
}
.sy-auth-step--on .sy-auth-num {
  background: var(--sy-accent);
  border-color: var(--sy-accent);
  color: var(--sy-on-accent);
}
.sy-auth-step--done .sy-auth-num {
  border-color: var(--sy-accent);
  color: var(--sy-accent);
}
.sy-auth-card {
  padding: 32px 28px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-xl);
  background: var(--sy-surface);
  box-shadow: var(--sy-e1);
}
@media (max-width: 479px) {
  .sy-auth-card { padding: 24px 20px; }
}
.sy-auth-foot {
  margin-top: 16px;
  text-align: center;
  color: var(--sy-faint);
}
</style>
