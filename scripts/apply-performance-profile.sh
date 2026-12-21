#!/bin/bash

# Script to apply different performance profiles to the OpenObserve Operator

set -e

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

NAMESPACE=${NAMESPACE:-o2operator}

# set_settings merges KEY="value" pairs into the ConfigMap; a patch keeps every key it does not name, such as the endpoint allowlist.
set_settings() {
    local json="" kv
    for kv in "$@"; do
        json+="${json:+,}\"${kv%%=*}\":\"${kv#*=}\""
    done
    if ! kubectl get configmap openobserve-operator-config -n "$NAMESPACE" >/dev/null 2>&1; then
        kubectl create configmap openobserve-operator-config -n "$NAMESPACE"
    fi
    kubectl patch configmap openobserve-operator-config -n "$NAMESPACE" --type merge -p "{\"data\":{${json}}}"
}

apply_profile() {
    local profile=$1

    case $profile in
        "minimal")
            echo -e "${BLUE}Applying Minimal Performance Profile...${NC}"
            set_settings \
                ALERT_CONTROLLER_CONCURRENCY="1" \
                TEMPLATE_CONTROLLER_CONCURRENCY="1" \
                DESTINATION_CONTROLLER_CONCURRENCY="1" \
                PIPELINE_CONTROLLER_CONCURRENCY="1" \
                FUNCTION_CONTROLLER_CONCURRENCY="1" \
                CONFIG_CONTROLLER_CONCURRENCY="1" \
                O2_RATE_LIMIT_RPS="5" \
                O2_RATE_LIMIT_BURST="10" \
                O2_MAX_CONNS_PER_HOST="5" \
                O2_MAX_IDLE_CONNS="50" \
                O2_MAX_IDLE_CONNS_PER_HOST="5" \
                O2_IDLE_CONN_TIMEOUT="60s" \
                O2_HTTP_TIMEOUT="30s" \
                O2OPERATOR_LOG_LEVEL="info"
            ;;

        "balanced")
            echo -e "${BLUE}Applying Balanced Performance Profile...${NC}"
            set_settings \
                ALERT_CONTROLLER_CONCURRENCY="5" \
                TEMPLATE_CONTROLLER_CONCURRENCY="3" \
                DESTINATION_CONTROLLER_CONCURRENCY="5" \
                PIPELINE_CONTROLLER_CONCURRENCY="3" \
                FUNCTION_CONTROLLER_CONCURRENCY="2" \
                CONFIG_CONTROLLER_CONCURRENCY="1" \
                O2_RATE_LIMIT_RPS="25" \
                O2_RATE_LIMIT_BURST="50" \
                O2_MAX_CONNS_PER_HOST="25" \
                O2_MAX_IDLE_CONNS="200" \
                O2_MAX_IDLE_CONNS_PER_HOST="25" \
                O2_IDLE_CONN_TIMEOUT="90s" \
                O2_HTTP_TIMEOUT="45s" \
                O2OPERATOR_LOG_LEVEL="info"
            ;;

        "high")
            echo -e "${BLUE}Applying High Performance Profile...${NC}"
            set_settings \
                ALERT_CONTROLLER_CONCURRENCY="20" \
                TEMPLATE_CONTROLLER_CONCURRENCY="10" \
                DESTINATION_CONTROLLER_CONCURRENCY="20" \
                PIPELINE_CONTROLLER_CONCURRENCY="10" \
                FUNCTION_CONTROLLER_CONCURRENCY="5" \
                CONFIG_CONTROLLER_CONCURRENCY="3" \
                O2_RATE_LIMIT_RPS="50" \
                O2_RATE_LIMIT_BURST="100" \
                O2_MAX_CONNS_PER_HOST="50" \
                O2_MAX_IDLE_CONNS="500" \
                O2_MAX_IDLE_CONNS_PER_HOST="50" \
                O2_IDLE_CONN_TIMEOUT="120s" \
                O2_HTTP_TIMEOUT="60s" \
                O2OPERATOR_LOG_LEVEL="info"
            ;;

        "extreme")
            echo -e "${YELLOW}Warning: Extreme profile may overwhelm OpenObserve!${NC}"
            read -p "Are you sure? (y/N): " confirm
            if [[ $confirm != "y" ]]; then
                echo "Cancelled"
                return 1
            fi
            echo -e "${BLUE}Applying Extreme Performance Profile...${NC}"
            set_settings \
                ALERT_CONTROLLER_CONCURRENCY="50" \
                TEMPLATE_CONTROLLER_CONCURRENCY="25" \
                DESTINATION_CONTROLLER_CONCURRENCY="50" \
                PIPELINE_CONTROLLER_CONCURRENCY="25" \
                FUNCTION_CONTROLLER_CONCURRENCY="10" \
                CONFIG_CONTROLLER_CONCURRENCY="5" \
                O2_RATE_LIMIT_RPS="100" \
                O2_RATE_LIMIT_BURST="200" \
                O2_MAX_CONNS_PER_HOST="100" \
                O2_MAX_IDLE_CONNS="1000" \
                O2_MAX_IDLE_CONNS_PER_HOST="100" \
                O2_IDLE_CONN_TIMEOUT="300s" \
                O2_HTTP_TIMEOUT="120s" \
                O2OPERATOR_LOG_LEVEL="debug"
            ;;

        "custom")
            echo -e "${BLUE}Custom Configuration${NC}"
            read -p "Alert Controller Concurrency (1-50): " alert_c
            read -p "Template Controller Concurrency (1-25): " template_c
            read -p "Destination Controller Concurrency (1-50): " dest_c
            read -p "Pipeline Controller Concurrency (1-25): " pipeline_c
            read -p "Rate Limit RPS (1-100): " rps
            read -p "Rate Limit Burst (1-200): " burst
            read -p "Max Connections per Host (1-100): " max_conn
            for v in "$alert_c" "$template_c" "$dest_c" "$pipeline_c" "$rps" "$burst" "$max_conn"; do
                if [[ -n $v && ! $v =~ ^[0-9]+$ ]]; then
                    echo -e "${RED}Not a whole number: $v${NC}"
                    return 1
                fi
            done

            set_settings \
                ALERT_CONTROLLER_CONCURRENCY="${alert_c:-5}" \
                TEMPLATE_CONTROLLER_CONCURRENCY="${template_c:-3}" \
                DESTINATION_CONTROLLER_CONCURRENCY="${dest_c:-5}" \
                PIPELINE_CONTROLLER_CONCURRENCY="${pipeline_c:-3}" \
                FUNCTION_CONTROLLER_CONCURRENCY="2" \
                CONFIG_CONTROLLER_CONCURRENCY="1" \
                O2_RATE_LIMIT_RPS="${rps:-25}" \
                O2_RATE_LIMIT_BURST="${burst:-50}" \
                O2_MAX_CONNS_PER_HOST="${max_conn:-25}" \
                O2_MAX_IDLE_CONNS="200" \
                O2_MAX_IDLE_CONNS_PER_HOST="${max_conn:-25}" \
                O2_IDLE_CONN_TIMEOUT="90s" \
                O2_HTTP_TIMEOUT="45s" \
                O2OPERATOR_LOG_LEVEL="info"
            ;;

        *)
            echo -e "${RED}Unknown profile: $profile${NC}"
            echo "Available profiles: minimal, balanced, high, extreme, custom"
            return 1
            ;;
    esac

    echo -e "${GREEN}✓ ConfigMap updated${NC}"

    # Restart operator
    echo -e "${YELLOW}Restarting operator...${NC}"
    kubectl rollout restart deployment/openobserve-operator -n $NAMESPACE
    kubectl rollout status deployment/openobserve-operator -n $NAMESPACE --timeout=60s

    echo -e "${GREEN}✓ Performance profile '$profile' applied successfully${NC}"

    # Show current settings
    echo ""
    echo -e "${BLUE}Current Settings:${NC}"
    kubectl get cm openobserve-operator-config -n $NAMESPACE -o yaml | grep -E "CONCURRENCY|RATE_LIMIT|MAX_CONNS" | sed 's/^/  /'
}

show_current() {
    echo -e "${BLUE}Current Performance Configuration:${NC}"
    echo ""

    if kubectl get cm openobserve-operator-config -n $NAMESPACE &>/dev/null; then
        kubectl get cm openobserve-operator-config -n $NAMESPACE -o yaml | grep -E "CONCURRENCY|RATE_LIMIT|MAX_CONNS|HTTP_TIMEOUT" | sed 's/^/  /'
    else
        echo -e "${YELLOW}No ConfigMap found. Using default values.${NC}"
    fi

    echo ""
    echo -e "${BLUE}Operator Status:${NC}"
    kubectl get deployment openobserve-operator -n $NAMESPACE
}

benchmark() {
    echo -e "${BLUE}Running Performance Benchmark...${NC}"

    # Get current settings
    alert_c=$(kubectl get cm openobserve-operator-config -n $NAMESPACE -o jsonpath='{.data.ALERT_CONTROLLER_CONCURRENCY}' 2>/dev/null || echo "1")
    rps=$(kubectl get cm openobserve-operator-config -n $NAMESPACE -o jsonpath='{.data.O2_RATE_LIMIT_RPS}' 2>/dev/null || echo "10")

    echo "Current settings:"
    echo "  Alert Concurrency: $alert_c"
    echo "  Rate Limit: $rps RPS"
    echo ""

    # Calculate theoretical throughput
    throughput=$((alert_c < rps ? alert_c : rps))
    echo "Theoretical throughput: $throughput resources/second"
    echo ""

    # Estimate processing times
    echo "Estimated processing times:"
    echo "  100 resources: $((100 / throughput)) seconds"
    echo "  500 resources: $((500 / throughput)) seconds"
    echo "  1000 resources: $((1000 / throughput)) seconds"
}

# Main menu
if [ $# -eq 0 ]; then
    echo -e "${BLUE}=== OpenObserve Operator Performance Profile Manager ===${NC}"
    echo ""
    echo "Usage: $0 <command> [options]"
    echo ""
    echo "Commands:"
    echo "  apply <profile>  Apply a performance profile"
    echo "  show            Show current configuration"
    echo "  benchmark       Run performance benchmark"
    echo ""
    echo "Profiles:"
    echo "  minimal    - Minimal resources (1 concurrent, 5 RPS)"
    echo "  balanced   - Balanced performance (5 concurrent, 25 RPS)"
    echo "  high       - High performance (20 concurrent, 50 RPS)"
    echo "  extreme    - Maximum performance (50 concurrent, 100 RPS)"
    echo "  custom     - Interactive custom configuration"
    echo ""
    echo "Examples:"
    echo "  $0 apply balanced"
    echo "  $0 show"
    echo "  $0 benchmark"
    exit 0
fi

# Process commands
case $1 in
    apply)
        if [ -z "$2" ]; then
            echo -e "${RED}Error: Profile name required${NC}"
            echo "Available profiles: minimal, balanced, high, extreme, custom"
            exit 1
        fi
        apply_profile $2
        ;;
    show)
        show_current
        ;;
    benchmark)
        benchmark
        ;;
    *)
        echo -e "${RED}Unknown command: $1${NC}"
        echo "Use '$0' without arguments to see usage"
        exit 1
        ;;
esac